package service

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/ssh"
)

const secretPrefix = "v1:"

// InitCredentials loads the secret used to encrypt stored SSH passwords and the
// control plane SSH keys. Missing secrets are generated inside dataDir.
func (s *Service) InitCredentials(dataDir, secretKey string) error {
	key, err := loadOrCreateSecretKey(strings.TrimSpace(secretKey), filepath.Join(dataDir, "secret.key"))
	if err != nil {
		return err
	}
	s.secretKey = key

	keyFile := strings.TrimSpace(s.SSHKeyFile)
	if keyFile == "" {
		keyFile = filepath.Join(dataDir, "ssh", "id_ed25519")
		if err := ensureControlKey(keyFile); err != nil {
			return err
		}
	}
	if s.sshSigner, err = loadSSHSigner(keyFile, "ALCOROPS_SSH_KEY_FILE"); err != nil {
		return err
	}
	s.jumpSSHSigner = s.sshSigner
	if jumpFile := strings.TrimSpace(s.JumpSSHKeyFile); jumpFile != "" {
		if s.jumpSSHSigner, err = loadSSHSigner(jumpFile, "ALCOROPS_JUMP_SSH_KEY_FILE"); err != nil {
			return err
		}
	}
	return nil
}

// ControlPublicKey returns the authorized_keys line for the control plane key.
func (s *Service) ControlPublicKey() string {
	if s.sshSigner == nil {
		return ""
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(s.sshSigner.PublicKey()))) + " alcorops"
}

func loadOrCreateSecretKey(configured, file string) ([]byte, error) {
	if configured != "" {
		sum := sha256.Sum256([]byte(configured))
		return sum[:], nil
	}
	if raw, err := os.ReadFile(file); err == nil {
		key, err := hex.DecodeString(strings.TrimSpace(string(raw)))
		if err != nil || len(key) != 32 {
			return nil, fmt.Errorf("%s 内容无效", file)
		}
		return key, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if err := writeNewFile(file, []byte(hex.EncodeToString(key)+"\n")); err != nil {
		return nil, fmt.Errorf("生成 %s: %w", file, err)
	}
	return key, nil
}

func ensureControlKey(file string) error {
	if _, err := os.Stat(file); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	block, err := ssh.MarshalPrivateKey(priv, "alcorops")
	if err != nil {
		return err
	}
	if err := writeNewFile(file, pem.EncodeToMemory(block)); err != nil {
		return fmt.Errorf("生成控制面 SSH 密钥: %w", err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		return err
	}
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub))) + " alcorops\n"
	return os.WriteFile(file+".pub", []byte(line), 0o644)
}

func writeNewFile(file string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func (s *Service) encryptSecret(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	aead, err := s.secretAEAD()
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := aead.Seal(nonce, nonce, []byte(plain), nil)
	return secretPrefix + base64.StdEncoding.EncodeToString(sealed), nil
}

func (s *Service) decryptSecret(enc string) (string, error) {
	if enc == "" {
		return "", nil
	}
	aead, err := s.secretAEAD()
	if err != nil {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(enc, secretPrefix))
	if err != nil || !strings.HasPrefix(enc, secretPrefix) || len(raw) < aead.NonceSize() {
		return "", fmt.Errorf("保存的 SSH 密码无法读取，请编辑节点重新填写")
	}
	plain, err := aead.Open(nil, raw[:aead.NonceSize()], raw[aead.NonceSize():], nil)
	if err != nil {
		return "", fmt.Errorf("保存的 SSH 密码无法解密，请编辑节点重新填写")
	}
	return string(plain), nil
}

func (s *Service) secretAEAD() (cipher.AEAD, error) {
	if len(s.secretKey) != 32 {
		return nil, fmt.Errorf("控制面未初始化密码加密密钥")
	}
	block, err := aes.NewCipher(s.secretKey)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}
