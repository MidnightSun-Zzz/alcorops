package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

const nodeSSHConnectTimeout = 15 * time.Second

// NodeConnection describes how the control plane reaches a node over SSH.
// Empty HostKey/JumpHostKey values accept and record the host key on first use.
type NodeConnection struct {
	Host         string
	Port         int
	User         string
	Password     string
	JumpHost     string
	JumpPort     int
	JumpUser     string
	JumpPassword string
	HostKey      string
	JumpHostKey  string
}

type NodeConnectionResult struct {
	HostKey     string
	JumpHostKey string
}

// ConnectionError is a readable SSH connection failure shown to operators.
type ConnectionError struct{ msg string }

func (e *ConnectionError) Error() string { return e.msg }

func connectionErrorf(format string, args ...any) error {
	return &ConnectionError{msg: fmt.Sprintf(format, args...)}
}

var errHostKeyChanged = errors.New("host key changed")

func (c NodeConnection) targetAddr() string {
	return net.JoinHostPort(c.Host, fmt.Sprint(c.Port))
}

func (c NodeConnection) jumpAddr() string {
	return net.JoinHostPort(c.JumpHost, fmt.Sprint(c.JumpPort))
}

func (c *NodeConnection) normalize() error {
	c.Host = strings.TrimSpace(c.Host)
	c.User = strings.TrimSpace(c.User)
	c.JumpHost = strings.TrimSpace(c.JumpHost)
	c.JumpUser = strings.TrimSpace(c.JumpUser)
	if c.Port == 0 {
		c.Port = 22
	}
	if c.User == "" {
		c.User = "root"
	}
	if c.Host == "" || !sshHostPattern.MatchString(c.Host) {
		return fmt.Errorf("主机地址无效")
	}
	if c.Port < 1 || c.Port > 65535 {
		return fmt.Errorf("端口必须在 1-65535 之间")
	}
	if !sshUserPattern.MatchString(c.User) {
		return fmt.Errorf("用户名无效")
	}
	if c.JumpHost == "" {
		c.JumpPort, c.JumpUser, c.JumpPassword, c.JumpHostKey = 0, "", "", ""
		return nil
	}
	if !sshHostPattern.MatchString(c.JumpHost) {
		return fmt.Errorf("跳板机地址无效")
	}
	if c.JumpPort == 0 {
		c.JumpPort = 22
	}
	if c.JumpPort < 1 || c.JumpPort > 65535 {
		return fmt.Errorf("跳板机端口必须在 1-65535 之间")
	}
	if c.JumpUser == "" {
		c.JumpUser = c.User
	}
	if !sshUserPattern.MatchString(c.JumpUser) {
		return fmt.Errorf("跳板机用户名无效")
	}
	return nil
}

// CheckNodeConnection logs in to the node (through the jump host when set) and
// confirms the account can run privileged commands.
func (s *Service) CheckNodeConnection(ctx context.Context, c NodeConnection) (NodeConnectionResult, error) {
	if err := c.normalize(); err != nil {
		return NodeConnectionResult{}, err
	}
	if s.ProbeNode != nil {
		return s.ProbeNode(ctx, c)
	}
	cli, closeSSH, result, err := s.dialNode(ctx, c)
	if err != nil {
		return result, err
	}
	defer closeSSH()
	if c.User != "root" {
		prefix, stdin := sudoCommand(c.User, c.Password)
		if _, err := runSSHCommandInput(ctx, cli, prefix+"true", stdin); err != nil {
			return result, connectionErrorf("已登录，但用户 %s 无法使用 sudo", c.User)
		}
	}
	return result, nil
}

func sudoCommand(user, password string) (prefix, stdin string) {
	switch {
	case user == "root":
		return "", ""
	case password != "":
		return "sudo -S -p '' ", password + "\n"
	default:
		return "sudo -n ", ""
	}
}

func (s *Service) authMethods(signer ssh.Signer, password string) []ssh.AuthMethod {
	methods := make([]ssh.AuthMethod, 0, 3)
	if signer != nil {
		methods = append(methods, ssh.PublicKeys(signer))
	}
	if password != "" {
		methods = append(methods, ssh.Password(password), ssh.KeyboardInteractive(
			func(_, _ string, questions []string, _ []bool) ([]string, error) {
				answers := make([]string, len(questions))
				for i := range answers {
					answers[i] = password
				}
				return answers, nil
			}))
	}
	return methods
}

func hostKeyCallback(expected string, captured *string) ssh.HostKeyCallback {
	return func(_ string, _ net.Addr, key ssh.PublicKey) error {
		fp := ssh.FingerprintSHA256(key)
		if expected != "" && fp != expected {
			return errHostKeyChanged
		}
		*captured = fp
		return nil
	}
}

func (s *Service) dialNode(ctx context.Context, c NodeConnection) (*ssh.Client, func(), NodeConnectionResult, error) {
	var result NodeConnectionResult
	targetCfg := &ssh.ClientConfig{
		User:              c.User,
		Auth:              s.authMethods(s.sshSigner, c.Password),
		HostKeyAlgorithms: preferEd25519HostKey(),
		HostKeyCallback:   hostKeyCallback(c.HostKey, &result.HostKey),
	}
	firstAddr, firstCfg, firstName := c.targetAddr(), targetCfg, "目标机"
	if c.JumpHost != "" {
		firstAddr, firstName = c.jumpAddr(), "跳板机"
		firstCfg = &ssh.ClientConfig{
			User:              c.JumpUser,
			Auth:              s.authMethods(s.jumpSSHSigner, c.JumpPassword),
			HostKeyAlgorithms: preferEd25519HostKey(),
			HostKeyCallback:   hostKeyCallback(c.JumpHostKey, &result.JumpHostKey),
		}
	}
	if len(firstCfg.Auth) == 0 || len(targetCfg.Auth) == 0 {
		return nil, nil, result, connectionErrorf("控制面没有可用的 SSH 密钥，请填写密码")
	}

	connectCtx, cancel := context.WithTimeout(ctx, nodeSSHConnectTimeout)
	defer cancel()
	tcp, err := (&net.Dialer{}).DialContext(connectCtx, "tcp", firstAddr)
	if err != nil {
		if connectCtx.Err() != nil {
			return nil, nil, result, connectionErrorf("连接%s %s 超时", firstName, firstAddr)
		}
		return nil, nil, result, connectionErrorf("无法连接%s %s", firstName, firstAddr)
	}
	stopConnect := context.AfterFunc(connectCtx, func() { _ = tcp.Close() })
	defer stopConnect()
	stopTask := context.AfterFunc(ctx, func() { _ = tcp.Close() })
	closeSSH := func() {
		stopTask()
		_ = tcp.Close()
	}
	conn, chans, reqs, err := ssh.NewClientConn(tcp, firstAddr, firstCfg)
	if err != nil {
		closeSSH()
		return nil, nil, result, describeHandshakeError(connectCtx, firstName, firstAddr, err)
	}
	first := ssh.NewClient(conn, chans, reqs)
	if c.JumpHost == "" {
		return first, closeSSH, result, nil
	}

	second, err := first.DialContext(connectCtx, "tcp", c.targetAddr())
	if err != nil {
		closeSSH()
		return nil, nil, result, connectionErrorf("跳板机无法连接目标机 %s", c.targetAddr())
	}
	conn, chans, reqs, err = ssh.NewClientConn(second, c.targetAddr(), targetCfg)
	if err != nil {
		closeSSH()
		return nil, nil, result, describeHandshakeError(connectCtx, "目标机", c.targetAddr(), err)
	}
	return ssh.NewClient(conn, chans, reqs), closeSSH, result, nil
}

func describeHandshakeError(ctx context.Context, name, addr string, err error) error {
	switch {
	case errors.Is(err, errHostKeyChanged):
		return connectionErrorf("%s %s 的身份已变化，请编辑节点重新连接", name, addr)
	case strings.Contains(err.Error(), "unable to authenticate"):
		return connectionErrorf("%s %s 登录失败：密码错误或未授权控制面公钥", name, addr)
	case ctx.Err() != nil:
		return connectionErrorf("连接%s %s 超时", name, addr)
	default:
		return connectionErrorf("%s %s SSH 握手失败：%v", name, addr, err)
	}
}

func loadSSHSigner(keyFile, setting string) (ssh.Signer, error) {
	file, err := os.Open(keyFile)
	if err != nil {
		return nil, fmt.Errorf("无法读取 %s 指向的密钥文件", setting)
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s 必须指向普通文件", setting)
	}
	if mode := info.Mode().Perm(); mode != 0o400 && mode != 0o600 {
		return nil, fmt.Errorf("%s 对应的密钥文件权限必须为 0400 或 0600", setting)
	}

	const maxKeyBytes = 64 << 10
	key, err := io.ReadAll(io.LimitReader(file, maxKeyBytes+1))
	defer clear(key)
	if err != nil || len(key) == 0 || len(key) > maxKeyBytes {
		return nil, fmt.Errorf("无法读取 %s 对应的 SSH 私钥", setting)
	}
	signer, err := ssh.ParsePrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("%s 必须是无口令的 SSH 私钥", setting)
	}
	return signer, nil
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
