package core

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"yunway/gate/internal/config"
	"yunway/gate/internal/ids"
	"yunway/gate/internal/secret"
	"yunway/gate/internal/store"
)

// MigrateAccounts 在维护窗口内将旧版用户凭据转换为共享账号，冲突时原文件保持完整。
func MigrateAccounts(cfg *config.Config) error {
	master, err := secret.LoadKeyFile(cfg.MasterKeyFile)
	if err != nil {
		return err
	}
	keys, err := secret.NewKeyring(master)
	if err != nil {
		return err
	}
	db, err := store.Open(cfg.DataDir)
	if err != nil {
		return err
	}
	if db.Snapshot().Version == 2 {
		return nil
	}
	return db.Update(func(st *store.State) error {
		if st.Version == 2 {
			return nil
		}
		if st.Version != 1 {
			return fmt.Errorf("不支持的数据版本 %d", st.Version)
		}
		for _, old := range st.Credentials {
			old.Bindings = []string{old.LegacyUserID}
			old.LegacyUserID = ""
		}
		st.Version = 2
		return mergeAccounts(st, keys)
	})
}

// 密文绑定账号 ID，合并时保留其中一份完整的凭据。
func mergeAccounts(st *store.State, keys *secret.Keyring) error {
	seen := make(map[string]*store.Credential)
	var accounts []*store.Credential
	for _, old := range st.Credentials {
		key := old.ServerID + "/" + st.ServerByID(old.ServerID).AccountName(old.Username)
		c := seen[key]
		if c == nil {
			seen[key] = old
			accounts = append(accounts, old)
			continue
		}
		pw, err := keys.Decrypt(c.PasswordEnc, credAD(c.ID))
		if err != nil {
			return err
		}
		other, err := keys.Decrypt(old.PasswordEnc, credAD(old.ID))
		if err != nil {
			return err
		}
		if pw != other || c.Pending != nil || old.Pending != nil {
			return fmt.Errorf("服务器 %s 的重复账号 %q 存在不同密码或待确认的改密，请先核对密码及改密任务", old.ServerID, old.Username)
		}
		c.Bindings = append(c.Bindings, old.Bindings...)
	}
	st.Credentials = accounts
	return nil
}

// SetCredential 分配或更新账号。已有账号可以留空密码以复用当前凭据。
func (c *Core) SetCredential(serverID, userID, winUser, winPass string) (*store.Credential, error) {
	var account *store.Credential
	err := c.Store.Update(func(st *store.State) error {
		var err error
		account, err = c.setCredential(st, serverID, userID, winUser, winPass)
		return err
	})
	return account, err
}

// setCredential runs inside the caller's state transaction.
func (c *Core) setCredential(st *store.State, serverID, userID, winUser, winPass string) (*store.Credential, error) {
	winUser = strings.TrimSpace(winUser)
	var account *store.Credential
	srv := st.ServerByID(serverID)
	if srv == nil {
		return nil, ErrServerUnknown
	}
	if userID != "" && st.UserByID(userID) == nil {
		return nil, store.ErrNotFound
	}
	if srv.AccountName(winUser) == "" {
		return nil, errors.New("Windows 用户名不能为空")
	}
	var previous *store.Credential
	for _, cr := range st.CredentialsOfServer(serverID) {
		if srv.AccountName(cr.Username) == srv.AccountName(winUser) {
			account = cr
		}
		if slices.Contains(cr.Bindings, userID) {
			previous = cr
		}
	}
	if account == nil {
		if winPass == "" {
			return nil, errors.New("新账号需要提供 Windows 密码")
		}
		account = &store.Credential{ID: ids.New(), ServerID: serverID, Username: winUser}
		st.Credentials = append(st.Credentials, account)
	} else if winPass != "" {
		current, err := c.DecryptCredentialPassword(account.ID, account.PasswordEnc)
		if err != nil {
			return nil, err
		}
		if current == winPass {
			winPass = ""
		} else if previous != account {
			return nil, errors.New("这个账号已有不同的密码，分配已有账号时请留空密码")
		} else if account.Pending != nil {
			return nil, errors.New("请等待当前改密任务确认后再修改密码")
		}
	}
	if winPass != "" {
		enc, err := c.EncryptCredentialPassword(account.ID, winPass)
		if err != nil {
			return nil, err
		}
		account.PasswordEnc = enc
		account.Version++
		account.UpdatedAt = c.Now()
	}
	if previous != account {
		if previous != nil {
			st.Unbind(previous, userID)
		}
		account.Bindings = append(account.Bindings, userID)
	}
	return account, nil
}
