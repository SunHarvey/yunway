// Package store 保存云栈·关的业务数据：用户、服务器、Windows 凭据、授权。
//
// 数据量很小（几十到几百条），所以整体存成一个 JSON 状态文件：
//   - 读：内存里保存一份只读快照，文件被其他进程（例如命令行工具）改过时自动重新加载。
//   - 写：先加文件锁，重新读取最新内容，在副本上修改，写入临时文件后原子替换。
//
// 这样服务进程和命令行工具可以同时安全地读写同一个文件。
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

const stateFileName = "state.json"

// ErrNotFound 表示记录不存在。
var ErrNotFound = errors.New("记录不存在")

// User 是云栈的使用者或管理员。
type User struct {
	ID           string `json:"id"`
	Username     string `json:"username"`
	DisplayName  string `json:"display_name"`
	PasswordHash string `json:"password_hash"`
	// TOTPSecretEnc 是加密后的 TOTP 密钥，为空表示未开启二次验证。
	TOTPSecretEnc string `json:"totp_secret_enc,omitempty"`
	IsAdmin       bool   `json:"is_admin"`
	Disabled      bool   `json:"disabled"`
	// TokenGen 是令牌代次，加一后该用户所有已登录的会话失效。
	TokenGen      uint32    `json:"token_gen"`
	ClientSession uint64    `json:"client_session,omitempty"`
	LastTOTPStep  int64     `json:"last_totp_step,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// Server 是一台 Windows 服务器。
type Server struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Group       string `json:"group"`
	Address     string `json:"address"` // 同一 VPC 用内网地址，否则用公网地址，例如 172.16.0.10:3389
	Description string `json:"description,omitempty"`
	// PubKeyFingerprint 是 Windows 远程桌面证书公钥的 SHA-256（Gate 连接 Windows 时取得），为空表示尚未记录。
	PubKeyFingerprint string     `json:"pubkey_fingerprint,omitempty"`
	PubKeyPinnedAt    *time.Time `json:"pubkey_pinned_at,omitempty"`
	// AgentKeyHash 是改密代理密钥的 SHA-256，为空表示没有配置改密代理。
	ComputerName  string     `json:"computer_name,omitempty"` // Windows 改密代理报告的本机名
	AgentKeyHash  string     `json:"agent_key_hash,omitempty"`
	AgentLastSeen *time.Time `json:"agent_last_seen,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

// Credential 是登录某台 Windows 服务器用的账号密码。
// Bindings 保存使用这个账号的用户 ID；空字符串表示服务器的默认账号。
type Credential struct {
	ID           string           `json:"id"`
	ServerID     string           `json:"server_id"`
	LegacyUserID string           `json:"user_id,omitempty"` // 仅读取旧版数据
	Bindings     []string         `json:"bindings,omitempty"`
	Username     string           `json:"username"`
	PasswordEnc  string           `json:"password_enc"`
	Version      int              `json:"version"`
	Pending      *PendingRotation `json:"pending,omitempty"`
	UpdatedAt    time.Time        `json:"updated_at"`
	RotatedAt    *time.Time       `json:"rotated_at,omitempty"`
}

// PendingRotation 是一次正在进行的自动改密：新密码已生成，等待 Windows 上的改密代理执行并确认。
type PendingRotation struct {
	PasswordEnc string    `json:"password_enc"`
	Version     int       `json:"version"`
	CreatedAt   time.Time `json:"created_at"`
	Attempts    int       `json:"attempts"`
	LastError   string    `json:"last_error,omitempty"`
}

// Grant 是一条授权：某个用户可以连接某台服务器，或某个分组下的所有服务器。
type Grant struct {
	ID       string `json:"id"`
	UserID   string `json:"user_id"`
	ServerID string `json:"server_id,omitempty"`
	Group    string `json:"group,omitempty"`
}

// State 是状态文件的全部内容。拿到的快照一律只读，修改必须通过 Store.Update。
type State struct {
	Version     int           `json:"version"`
	Users       []*User       `json:"users"`
	Servers     []*Server     `json:"servers"`
	Credentials []*Credential `json:"credentials"`
	Grants      []*Grant      `json:"grants"`
}

// Store 管理状态文件。
type Store struct {
	path     string
	lockPath string

	mu    sync.Mutex
	state *State
	// fi 是上次加载时状态文件的信息。每次写入都会替换文件（inode 改变），
	// 所以用 os.SameFile 加修改时间和大小就能可靠地发现其他进程的修改。
	fi os.FileInfo
}

// Open 打开（不存在时创建）数据目录下的状态文件。
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &Store{
		path:     filepath.Join(dir, stateFileName),
		lockPath: filepath.Join(dir, stateFileName+".lock"),
	}
	if _, err := os.Stat(s.path); errors.Is(err, os.ErrNotExist) {
		if err := s.withLock(func() error {
			if _, err := os.Stat(s.path); err == nil {
				return nil // 其他进程刚刚创建
			}
			return s.writeLocked(&State{Version: 2})
		}); err != nil {
			return nil, err
		}
	}
	if err := s.reloadIfChanged(true); err != nil {
		return nil, err
	}
	return s, nil
}

// Path 返回状态文件路径。
func (s *Store) Path() string { return s.path }

// ReadCurrent reads the authoritative file without the Snapshot stale-cache fallback.
func (s *Store) ReadCurrent() (*State, error) {
	st, _, err := s.readFile()
	return st, err
}

// Snapshot 返回当前数据的只读快照。文件被其他进程修改过时会先重新加载。
func (s *Store) Snapshot() *State {
	if err := s.reloadIfChanged(false); err != nil {
		// 读取失败时继续使用旧快照，不影响正在提供的服务。
		fmt.Fprintf(os.Stderr, "store: 重新加载状态文件失败: %v\n", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// Update 在文件锁保护下修改数据。fn 收到的是最新数据的副本，返回错误时不会保存任何修改。
func (s *Store) Update(fn func(st *State) error) error {
	return s.withLock(func() error {
		cur, _, err := s.readFile()
		if err != nil {
			return err
		}
		next, err := cur.clone()
		if err != nil {
			return err
		}
		if err := fn(next); err != nil {
			return err
		}
		if err := next.validate(); err != nil {
			return err
		}
		return s.writeLocked(next)
	})
}

func (s *Store) readFile() (*State, os.FileInfo, error) {
	f, err := os.Open(s.path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return nil, nil, err
	}
	st, err := decodeState(b)
	if err != nil {
		return nil, nil, fmt.Errorf("解析状态文件失败: %w", err)
	}
	return st, fi, nil
}

func (s *Store) reloadIfChanged(force bool) error {
	fi, err := os.Stat(s.path)
	if err != nil {
		return err
	}
	s.mu.Lock()
	same := !force && s.state != nil && s.fi != nil && os.SameFile(fi, s.fi) &&
		fi.ModTime().Equal(s.fi.ModTime()) && fi.Size() == s.fi.Size()
	s.mu.Unlock()
	if same {
		return nil
	}
	st, nfi, err := s.readFile()
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.state, s.fi = st, nfi
	s.mu.Unlock()
	return nil
}

// writeLocked 原子地写入状态文件，调用方必须持有文件锁。
func (s *Store) writeLocked(st *State) error {
	if err := writeJSON(s.path, st); err != nil {
		return err
	}
	fi, err := os.Stat(s.path)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.state, s.fi = st, fi
	s.mu.Unlock()
	return nil
}

// writeJSON 必须在文件锁内调用。
func writeJSON(path string, value any) error {
	b, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(path, append(b, '\n'))
}

func writeAtomic(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	if d, err := os.Open(filepath.Dir(path)); err == nil {
		d.Sync()
		d.Close()
	}
	return nil
}

func (s *Store) withLock(fn func() error) error {
	return withFileLock(s.lockPath, fn)
}

func withFileLock(path string, fn func() error) error {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := lockFile(f); err != nil {
		return fmt.Errorf("获取状态文件锁失败: %w", err)
	}
	defer unlockFile(f)
	return fn()
}

// CopyTo 把当前状态文件复制到 dst（用于备份），复制期间持有文件锁。
func (s *Store) CopyTo(dst string) error {
	_, err := s.copyBackup(dst, false)
	return err
}

// EnsureBackup preserves a valid daily snapshot, or atomically replaces an incomplete one.
func (s *Store) EnsureBackup(dst string) (bool, error) { return s.copyBackup(dst, true) }

func decodeState(b []byte) (*State, error) {
	var st State
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, err
	}
	if st.Version != 1 && st.Version != 2 {
		return nil, fmt.Errorf("不支持的数据版本 %d", st.Version)
	}
	if slices.Contains(st.Users, nil) || slices.Contains(st.Servers, nil) ||
		slices.Contains(st.Credentials, nil) || slices.Contains(st.Grants, nil) {
		return nil, errors.New("状态文件包含空记录")
	}
	return &st, nil
}

func validateBackup(b []byte) error {
	st, err := decodeState(b)
	if err != nil {
		return err
	}
	// Pre-migration snapshots can still be restored.
	if st.Version == 1 {
		return nil
	}
	return st.validate()
}

func (s *Store) copyBackup(dst string, keepValid bool) (bool, error) {
	written := false
	err := s.withLock(func() error {
		if keepValid {
			b, err := os.ReadFile(dst)
			switch {
			case err == nil && validateBackup(b) == nil:
				return nil
			case err != nil && !errors.Is(err, os.ErrNotExist):
				return err
			}
		}
		b, err := os.ReadFile(s.path)
		if err != nil {
			return err
		}
		if err := validateBackup(b); err != nil {
			return fmt.Errorf("备份源数据无效: %w", err)
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return err
		}
		if err := writeAtomic(dst, b); err != nil {
			return err
		}
		written = true
		return nil
	})
	return written, err
}

func (st *State) clone() (*State, error) {
	b, err := json.Marshal(st)
	if err != nil {
		return nil, err
	}
	var out State
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// validate 检查数据的唯一性约束，防止写入不一致的数据。
func (st *State) validate() error {
	names := map[string]bool{}
	for _, u := range st.Users {
		k := strings.ToLower(u.Username)
		if names[k] {
			return fmt.Errorf("用户名 %q 重复", u.Username)
		}
		names[k] = true
	}
	snames := map[string]bool{}
	for _, s := range st.Servers {
		k := strings.ToLower(s.Name)
		if snames[k] {
			return fmt.Errorf("服务器名称 %q 重复", s.Name)
		}
		snames[k] = true
	}
	if st.Version != 2 {
		return fmt.Errorf("不支持的数据版本 %d", st.Version)
	}
	accounts := map[string]bool{}
	bindings := map[string]bool{}
	for _, c := range st.Credentials {
		srv := st.ServerByID(c.ServerID)
		key := c.ServerID + "/" + srv.AccountName(c.Username)
		if accounts[key] || len(c.Bindings) == 0 || c.LegacyUserID != "" {
			return fmt.Errorf("账号 %q 重复或缺少使用者", c.Username)
		}
		accounts[key] = true
		for _, id := range c.Bindings {
			key := c.ServerID + "/" + id
			if bindings[key] {
				return errors.New("同一台服务器的同一使用者只能分配一个账号")
			}
			bindings[key] = true
		}
	}
	return nil
}

// ---------- 查询辅助方法（都在只读快照上调用） ----------

// UserByName 按用户名查找（不区分大小写）。
func (st *State) UserByName(name string) *User {
	for _, u := range st.Users {
		if strings.EqualFold(u.Username, name) {
			return u
		}
	}
	return nil
}

// UserByID 按 ID 查找用户。
func (st *State) UserByID(id string) *User {
	for _, u := range st.Users {
		if u.ID == id {
			return u
		}
	}
	return nil
}

// ServerByID 按 ID 查找服务器。
func (st *State) ServerByID(id string) *Server {
	for _, s := range st.Servers {
		if s.ID == id {
			return s
		}
	}
	return nil
}

// ServerByName 按名称查找服务器（不区分大小写）。
func (st *State) ServerByName(name string) *Server {
	for _, s := range st.Servers {
		if strings.EqualFold(s.Name, name) {
			return s
		}
	}
	return nil
}

// ServerByIDOrName 先按 ID 再按名称查找服务器。
func (st *State) ServerByIDOrName(v string) *Server {
	if s := st.ServerByID(v); s != nil {
		return s
	}
	return st.ServerByName(v)
}

// CredentialByID 按 ID 查找凭据。
func (st *State) CredentialByID(id string) *Credential {
	for _, c := range st.Credentials {
		if c.ID == id {
			return c
		}
	}
	return nil
}

// CredentialFor 返回某个使用者连接某台服务器时使用的凭据：优先专用账号，其次默认账号。
func (st *State) CredentialFor(serverID, userID string) *Credential {
	var def *Credential
	for _, c := range st.Credentials {
		if c.ServerID != serverID {
			continue
		}
		if slices.Contains(c.Bindings, userID) {
			return c
		}
		if slices.Contains(c.Bindings, "") {
			def = c
		}
	}
	return def
}

// CredentialsForServers 批量解析所列服务器的凭据。每台服务器上，专用绑定优先于默认绑定。
func (st *State) CredentialsForServers(userID string, servers []*Server) map[string]*Credential {
	if len(servers) == 0 {
		return nil
	}
	result := make(map[string]*Credential, len(servers))
	for _, s := range servers {
		result[s.ID] = nil
	}
	explicit := make(map[string]bool)
	for _, c := range st.Credentials {
		if _, wanted := result[c.ServerID]; !wanted || explicit[c.ServerID] {
			continue
		}
		if slices.Contains(c.Bindings, userID) {
			explicit[c.ServerID] = true
			result[c.ServerID] = c
		} else if slices.Contains(c.Bindings, "") {
			result[c.ServerID] = c
		}
	}
	return result
}

// AccountName 将本机账号 user 与 .\user 视为同一账号，保留域名的区别。
func (srv *Server) AccountName(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	prefix, user, qualified := strings.Cut(name, `\`)
	if qualified && (prefix == "." || (srv != nil && srv.ComputerName != "" && strings.EqualFold(prefix, srv.ComputerName))) {
		return user
	}
	return name
}

// Unbind 只移除这一份分配；最后一个使用者移除时删除凭据。
func (st *State) Unbind(c *Credential, userID string) bool {
	i := slices.Index(c.Bindings, userID)
	if i < 0 {
		return false
	}
	c.Bindings = slices.Delete(c.Bindings, i, i+1)
	if len(c.Bindings) == 0 {
		st.RemoveCredential(c.ID)
	}
	return true
}

// CredentialsOfServer 返回某台服务器的全部凭据。
func (st *State) CredentialsOfServer(serverID string) []*Credential {
	var out []*Credential
	for _, c := range st.Credentials {
		if c.ServerID == serverID {
			out = append(out, c)
		}
	}
	return out
}

// IsGranted 判断用户是否有权连接服务器。
func (st *State) IsGranted(userID, serverID string) bool {
	srv := st.ServerByID(serverID)
	if srv == nil {
		return false
	}
	for _, g := range st.Grants {
		if g.UserID != userID {
			continue
		}
		if g.ServerID == serverID || (g.Group != "" && g.Group == srv.Group) {
			return true
		}
	}
	return false
}

// GrantedServers 返回用户有权连接的所有服务器（按分组、名称排序）。
func (st *State) GrantedServers(userID string) []*Server {
	servers, groups := make(map[string]bool), make(map[string]bool)
	for _, g := range st.Grants {
		if g.UserID != userID {
			continue
		}
		if g.ServerID != "" {
			servers[g.ServerID] = true
		}
		if g.Group != "" {
			groups[g.Group] = true
		}
	}
	var out []*Server
	for _, s := range st.Servers {
		if servers[s.ID] || groups[s.Group] {
			out = append(out, s)
		}
	}
	SortServers(out)
	return out
}

// GrantsOfUser 返回用户的全部授权。
func (st *State) GrantsOfUser(userID string) []*Grant {
	var out []*Grant
	for _, g := range st.Grants {
		if g.UserID == userID {
			out = append(out, g)
		}
	}
	return out
}

// Groups 返回所有服务器分组名称（去重排序）。
func (st *State) Groups() []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range st.Servers {
		if s.Group != "" && !seen[s.Group] {
			seen[s.Group] = true
			out = append(out, s.Group)
		}
	}
	sort.Strings(out)
	return out
}

// SortServers 按分组、名称排序。
func SortServers(list []*Server) {
	sort.Slice(list, func(i, j int) bool {
		if list[i].Group != list[j].Group {
			return list[i].Group < list[j].Group
		}
		return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name)
	})
}

// ---------- 修改辅助方法（只在 Update 的回调里调用） ----------

// RemoveServer 删除服务器及其凭据和授权。
func (st *State) RemoveServer(id string) bool {
	found := false
	servers := st.Servers[:0]
	for _, s := range st.Servers {
		if s.ID == id {
			found = true
			continue
		}
		servers = append(servers, s)
	}
	st.Servers = servers
	creds := st.Credentials[:0]
	for _, c := range st.Credentials {
		if c.ServerID != id {
			creds = append(creds, c)
		}
	}
	st.Credentials = creds
	grants := st.Grants[:0]
	for _, g := range st.Grants {
		if g.ServerID != id {
			grants = append(grants, g)
		}
	}
	st.Grants = grants
	return found
}

// RemoveCredential 删除凭据。
func (st *State) RemoveCredential(id string) bool {
	found := false
	out := st.Credentials[:0]
	for _, c := range st.Credentials {
		if c.ID == id {
			found = true
			continue
		}
		out = append(out, c)
	}
	st.Credentials = out
	return found
}

// SetGrants 用新的授权列表替换某个用户的全部授权。
func (st *State) SetGrants(userID string, grants []*Grant) {
	out := st.Grants[:0]
	for _, g := range st.Grants {
		if g.UserID != userID {
			out = append(out, g)
		}
	}
	st.Grants = append(out, grants...)
}
