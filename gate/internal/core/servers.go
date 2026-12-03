package core

import (
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"

	"yunway/gate/internal/ids"
	"yunway/gate/internal/store"
)

// NormalizeAddress 检查并规范化 Windows 地址：没写端口时补上 3389。
func NormalizeAddress(addr string) (string, error) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return "", errors.New("地址不能为空")
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		// 没有端口
		if strings.Contains(err.Error(), "missing port") {
			host, port = strings.Trim(addr, "[]"), "3389"
		} else {
			return "", fmt.Errorf("地址格式错误: %v", err)
		}
	}
	if host == "" {
		return "", errors.New("地址中缺少主机名或 IP")
	}
	p, err := strconv.Atoi(port)
	if err != nil || p <= 0 || p > 65535 {
		return "", errors.New("端口必须在 1-65535 之间")
	}
	return net.JoinHostPort(host, port), nil
}

// CreateServer 添加一台 Windows 服务器。
func (c *Core) CreateServer(name, group, addr, desc string) (*store.Server, error) {
	s, _, err := c.createServer(name, group, addr, desc, nil)
	return s, err
}

// CreateServerWithCredential creates a server and its default Windows account atomically.
func (c *Core) CreateServerWithCredential(name, group, addr, desc string, winUser, winPass string) (*store.Server, *store.Credential, error) {
	return c.createServer(name, group, addr, desc, &initialCredential{winUser, winPass})
}

type initialCredential struct{ user, password string }

func (c *Core) createServer(name, group, addr, desc string, credential *initialCredential) (*store.Server, *store.Credential, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 100 {
		return nil, nil, errors.New("服务器名称不能为空，且不超过 100 个字符")
	}
	a, err := NormalizeAddress(addr)
	if err != nil {
		return nil, nil, err
	}
	now := c.Now()
	s := &store.Server{ID: ids.New(), Name: name, Group: strings.TrimSpace(group), Address: a,
		Description: strings.TrimSpace(desc), CreatedAt: now, UpdatedAt: now}
	var account *store.Credential
	err = c.Store.Update(func(st *store.State) error {
		if st.ServerByName(name) != nil {
			return fmt.Errorf("服务器 %q 已存在", name)
		}
		st.Servers = append(st.Servers, s)
		if credential != nil {
			var err error
			account, err = c.setCredential(st, s.ID, "", credential.user, credential.password)
			return err
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return s, account, nil
}

// UpdateServer 修改服务器信息。地址变化时清空公钥指纹（换了机器需要重新记录）。
func (c *Core) UpdateServer(id, name, group, addr, desc string) error {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 100 {
		return errors.New("服务器名称不能为空，且不超过 100 个字符")
	}
	a, err := NormalizeAddress(addr)
	if err != nil {
		return err
	}
	return c.Store.Update(func(st *store.State) error {
		s := st.ServerByID(id)
		if s == nil {
			return ErrServerUnknown
		}
		if other := st.ServerByName(name); other != nil && other.ID != id {
			return fmt.Errorf("服务器 %q 已存在", name)
		}
		if s.Address != a {
			s.PubKeyFingerprint = ""
			s.PubKeyPinnedAt = nil
		}
		s.Name, s.Group, s.Address, s.Description = name, strings.TrimSpace(group), a, strings.TrimSpace(desc)
		s.UpdatedAt = c.Now()
		return nil
	})
}

var fingerprintRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// SetServerPubkey 手动设置服务器证书公钥指纹（64 位十六进制 SHA-256），fp 为空表示清除、下次连接时重新记录。
func (c *Core) SetServerPubkey(id, fp string) error {
	fp = strings.ToLower(strings.TrimSpace(fp))
	if fp != "" && !fingerprintRe.MatchString(fp) {
		return errors.New("指纹应为 64 位十六进制 SHA-256")
	}
	return c.Store.Update(func(st *store.State) error {
		s := st.ServerByID(id)
		if s == nil {
			return ErrServerUnknown
		}
		s.PubKeyFingerprint, s.PubKeyPinnedAt = fp, nil
		if fp != "" {
			now := c.Now()
			s.PubKeyPinnedAt = &now
		}
		return nil
	})
}
