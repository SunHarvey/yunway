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
	"os"
	"path/filepath"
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
	TokenGen  uint32    `json:"token_gen"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Server 是一台 Windows 服务器。
type Server struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Group       string `json:"group"`
	Address     string `json:"address"` // 内网地址，例如 172.16.0.10:3389
	Description string `json:"description,omitempty"`
	// PubKeyFingerprint 是 Windows 远程桌面证书公钥的 SHA-256（Gate 连接 Windows 时取得），为空表示尚未记录。
	PubKeyFingerprint string     `json:"pubkey_fingerprint,omitempty"`
	PubKeyPinnedAt    *time.Time `json:"pubkey_pinned_at,omitempty"`
	// AgentKeyHash 是改密代理密钥的 SHA-256，为空表示没有配置改密代理。
	AgentKeyHash  string     `json:"agent_key_hash,omitempty"`
	AgentLastSeen *time.Time `json:"agent_last_seen,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

// Credential 是登录某台 Windows 服务器用的账号密码。
// UserID 为空表示这台服务器的默认账号；不为空表示某个使用者专用的账号（优先使用）。
type Credential struct {
	ID          string           `json:"id"`
	ServerID    string           `json:"server_id"`
	UserID      string           `json:"user_id,omitempty"`
	Username    string           `json:"username"`
	PasswordEnc string           `json:"password_enc"`
	Version     int              `json:"version"`
	Pending     *PendingRotation `json:"pending,omitempty"`
	UpdatedAt   time.Time        `json:"updated_at"`
	RotatedAt   *time.Time       `json:"rotated_at,omitempty"`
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
			return s.writeLocked(&State{Version: 1})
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
	var st State
	dec := json.NewDecoder(f)
	if err := dec.Decode(&st); err != nil {
		return nil, nil, fmt.Errorf("解析状态文件失败: %w", err)
	}
	return &st, fi, nil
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
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	tmp := s.path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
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
	if err := os.Rename(tmp, s.path); err != nil {
		return err
	}
	if d, err := os.Open(filepath.Dir(s.path)); err == nil {
		d.Sync()
		d.Close()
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

func (s *Store) withLock(fn func() error) error {
	f, err := os.OpenFile(s.lockPath, os.O_RDWR|os.O_CREATE, 0o600)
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
	return s.withLock(func() error {
		b, err := os.ReadFile(s.path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return err
		}
		return os.WriteFile(dst, b, 0o600)
	})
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
	creds := map[string]bool{}
	for _, c := range st.Credentials {
		k := c.ServerID + "/" + c.UserID
		if creds[k] {
			return fmt.Errorf("同一台服务器的同一使用者只能有一个账号")
		}
		creds[k] = true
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
		if c.UserID == userID && userID != "" {
			return c
		}
		if c.UserID == "" {
			def = c
		}
	}
	return def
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
	var out []*Server
	for _, s := range st.Servers {
		if st.IsGranted(userID, s.ID) {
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
