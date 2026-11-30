package service

import (
	"context"
	"errors"
	"strings"

	"github.com/alcorops/alcorops/internal/server/store"
)

var ErrNodeExists = errors.New("节点 ID 已存在")

func connectionFromNode(n store.Node) NodeConnection {
	return NodeConnection{
		Host:        n.SSHHost,
		Port:        n.SSHPort,
		User:        n.SSHUser,
		JumpHost:    n.JumpHost,
		JumpPort:    n.JumpPort,
		JumpUser:    n.JumpUser,
		HostKey:     n.HostKey,
		JumpHostKey: n.JumpHostKey,
	}
}

func (s *Service) connectAndSeal(ctx context.Context, c NodeConnection) (*store.NodeCredentials, error) {
	result, err := s.CheckNodeConnection(ctx, c)
	if err != nil {
		return nil, err
	}
	creds := &store.NodeCredentials{HostKey: result.HostKey, JumpHostKey: result.JumpHostKey}
	if creds.SSHPasswordEnc, err = s.encryptSecret(c.Password); err != nil {
		return nil, err
	}
	if strings.TrimSpace(c.JumpHost) != "" {
		if creds.JumpPasswordEnc, err = s.encryptSecret(c.JumpPassword); err != nil {
			return nil, err
		}
	}
	return creds, nil
}

// RegisterNode saves a node only after the control plane has logged in to it.
func (s *Service) RegisterNode(ctx context.Context, n store.Node, password, jumpPassword string) (*store.Node, string, error) {
	if _, err := s.Store.GetNode(n.ID); err == nil {
		return nil, "", ErrNodeExists
	}
	c := connectionFromNode(n)
	c.HostKey, c.JumpHostKey = "", ""
	c.Password, c.JumpPassword = password, jumpPassword
	creds, err := s.connectAndSeal(ctx, c)
	if err != nil {
		return nil, "", err
	}
	n.HostKey, n.JumpHostKey = creds.HostKey, creds.JumpHostKey
	n.SSHPasswordEnc, n.JumpPasswordEnc = creds.SSHPasswordEnc, creds.JumpPasswordEnc
	return s.Store.CreateNode(n)
}

// UpdateNode applies node edits. Connection changes are saved only after a
// successful login; empty passwords keep the stored ones.
func (s *Service) UpdateNode(ctx context.Context, nodeID string, patch store.NodeMetaPatch, password, jumpPassword *string) (*store.Node, error) {
	node, err := s.Store.GetNode(nodeID)
	if err != nil {
		return nil, err
	}
	merged := *node
	patch.Apply(&merged)

	newPassword := password != nil && *password != ""
	newJumpPassword := jumpPassword != nil && *jumpPassword != ""
	touchesConnection := patch.SSHHost != nil || patch.SSHPort != nil || patch.SSHUser != nil ||
		patch.JumpHost != nil || patch.JumpPort != nil || patch.JumpUser != nil || newPassword || newJumpPassword
	changed := merged.SSHHost != node.SSHHost || merged.SSHPort != node.SSHPort || merged.SSHUser != node.SSHUser ||
		merged.JumpHost != node.JumpHost || merged.JumpPort != node.JumpPort || merged.JumpUser != node.JumpUser
	if touchesConnection && (changed || newPassword || newJumpPassword || !node.SSHVerified) {
		c := connectionFromNode(merged)
		c.HostKey, c.JumpHostKey = "", ""
		if c.Password, err = s.decryptSecret(node.SSHPasswordEnc); err != nil && !newPassword {
			return nil, err
		}
		if newPassword {
			c.Password = *password
		}
		if c.JumpPassword, err = s.decryptSecret(node.JumpPasswordEnc); err != nil && !newJumpPassword {
			return nil, err
		}
		if newJumpPassword {
			c.JumpPassword = *jumpPassword
		}
		if patch.Credentials, err = s.connectAndSeal(ctx, c); err != nil {
			return nil, err
		}
	}
	return s.Store.PatchNodeMeta(nodeID, patch)
}

// IssueManualAgentToken rotates the node token for a manual install.
func (s *Service) IssueManualAgentToken(nodeID string) (string, error) {
	node, err := s.Store.GetNode(nodeID)
	if err != nil {
		return "", err
	}
	if !node.AgentUninstalled || s.Hub.IsOnline(nodeID) {
		return "", errAgentInstalled
	}
	return s.Store.RotateNodeToken(nodeID)
}

var errAgentInstalled = errors.New("节点已安装 Agent")

func IsAgentInstalledError(err error) bool { return errors.Is(err, errAgentInstalled) }
