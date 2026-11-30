package service

import (
	"fmt"
	"io"
	"net"
	"os"

	"golang.org/x/crypto/ssh"

	"github.com/alcorops/alcorops/internal/shared/protocol"
)

type bootstrapSSHConfig struct {
	target *ssh.ClientConfig
	jump   *ssh.ClientConfig
}

func (s *Service) prepareBootstrapSSH(req protocol.BootstrapNodeRequest) (bootstrapSSHConfig, error) {
	targetAuth, err := bootstrapSSHAuth(req.AuthMethod, req.Password, s.SSHKeyFile, "ALCOROPS_SSH_KEY_FILE")
	if err != nil {
		return bootstrapSSHConfig{}, err
	}
	config := bootstrapSSHConfig{
		target: buildSSHClientConfig(req.SSHUser, targetAuth, req.HostFingerprint),
	}
	if req.JumpHost == "" {
		return config, nil
	}

	jumpAuth := targetAuth
	if req.JumpAuthMethod != "same" {
		jumpAuth, err = bootstrapSSHAuth(req.JumpAuthMethod, req.JumpPassword, s.JumpSSHKeyFile, "ALCOROPS_JUMP_SSH_KEY_FILE")
		if err != nil {
			return bootstrapSSHConfig{}, fmt.Errorf("跳板机 SSH 认证: %w", err)
		}
	}
	config.jump = buildSSHClientConfig(req.JumpUser, jumpAuth, req.JumpFingerprint)
	return config, nil
}

func bootstrapSSHAuth(method, password, keyFile, setting string) (ssh.AuthMethod, error) {
	if method == "password" {
		return ssh.Password(password), nil
	}
	if keyFile == "" {
		return nil, fmt.Errorf("控制面密钥尚未配置，请设置 %s", setting)
	}
	if info, err := os.Stat(keyFile); err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s 必须指向控制面可读取的普通文件", setting)
	}
	file, err := os.Open(keyFile)
	if err != nil {
		return nil, fmt.Errorf("控制面无法读取 %s 对应的密钥文件", setting)
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s 必须指向控制面可读取的普通文件", setting)
	}
	if mode := info.Mode().Perm(); mode != 0o400 && mode != 0o600 {
		return nil, fmt.Errorf("%s 对应的密钥文件权限必须为 0400 或 0600", setting)
	}

	const maxKeyBytes = 64 << 10
	key, err := io.ReadAll(io.LimitReader(file, maxKeyBytes+1))
	defer clear(key)
	if err != nil || len(key) == 0 || len(key) > maxKeyBytes {
		return nil, fmt.Errorf("无法读取 %s 对应的有效 SSH 密钥文件", setting)
	}
	signer, err := ssh.ParsePrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("%s 必须是控制面可无人值守读取的专用 SSH 私钥", setting)
	}
	return ssh.PublicKeys(signer), nil
}

func buildSSHClientConfig(user string, auth ssh.AuthMethod, fingerprint string) *ssh.ClientConfig {
	return &ssh.ClientConfig{
		User:              user,
		Auth:              []ssh.AuthMethod{auth},
		HostKeyAlgorithms: preferEd25519HostKey(),
		HostKeyCallback: func(host string, _ net.Addr, key ssh.PublicKey) error {
			if ssh.FingerprintSHA256(key) != fingerprint {
				return fmt.Errorf("SSH host key fingerprint mismatch for %s", host)
			}
			return nil
		},
	}
}

func preferEd25519HostKey() []string {
	algorithms := []string{ssh.KeyAlgoED25519}
	for _, algorithm := range ssh.SupportedAlgorithms().HostKeys {
		if algorithm != ssh.KeyAlgoED25519 {
			algorithms = append(algorithms, algorithm)
		}
	}
	return algorithms
}
