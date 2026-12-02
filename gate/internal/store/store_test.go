package store

import (
	"sync"
	"testing"
	"time"

	"yunway/gate/internal/ids"
)

func TestUpdateVisibleToOtherInstance(t *testing.T) {
	dir := t.TempDir()
	a, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Update(func(st *State) error {
		st.Users = append(st.Users, &User{ID: ids.New(), Username: "alice", CreatedAt: time.Now()})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if u := b.Snapshot().UserByName("ALICE"); u == nil {
		t.Fatal("另一个实例应该能看到新用户")
	}
}

func TestUpdateRollbackOnValidationError(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	add := func(name string) error {
		return s.Update(func(st *State) error {
			st.Users = append(st.Users, &User{ID: ids.New(), Username: name})
			return nil
		})
	}
	if err := add("bob"); err != nil {
		t.Fatal(err)
	}
	if err := add("Bob"); err == nil {
		t.Fatal("重复用户名应该报错")
	}
	if n := len(s.Snapshot().Users); n != 1 {
		t.Fatalf("用户数 = %d, 期望 1", n)
	}
}

func TestConcurrentUpdates(t *testing.T) {
	dir := t.TempDir()
	a, _ := Open(dir)
	b, _ := Open(dir)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		s := a
		if i%2 == 1 {
			s = b
		}
		go func() {
			defer wg.Done()
			if err := s.Update(func(st *State) error {
				st.Servers = append(st.Servers, &Server{ID: ids.New(), Name: ids.New()})
				return nil
			}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := len(a.Snapshot().Servers); n != 20 {
		t.Fatalf("服务器数 = %d, 期望 20（并发写入丢失）", n)
	}
}

func TestGrantsAndCredentials(t *testing.T) {
	st := &State{}
	u := &User{ID: ids.New(), Username: "u"}
	s1 := &Server{ID: ids.New(), Name: "web1", Group: "生产"}
	s2 := &Server{ID: ids.New(), Name: "web2", Group: "生产"}
	s3 := &Server{ID: ids.New(), Name: "test1", Group: "测试"}
	st.Users = []*User{u}
	st.Servers = []*Server{s1, s2, s3}
	st.Grants = []*Grant{{ID: ids.New(), UserID: u.ID, Group: "生产"}, {ID: ids.New(), UserID: u.ID, ServerID: s3.ID}}
	if got := len(st.GrantedServers(u.ID)); got != 3 {
		t.Fatalf("授权服务器数 = %d", got)
	}
	st.Grants = st.Grants[:1]
	if st.IsGranted(u.ID, s3.ID) {
		t.Fatal("test1 不应被授权")
	}
	def := &Credential{ID: ids.New(), ServerID: s1.ID, Bindings: []string{""}, Username: "shared"}
	own := &Credential{ID: ids.New(), ServerID: s1.ID, Bindings: []string{u.ID}, Username: "own"}
	st.Credentials = []*Credential{def, own}
	if c := st.CredentialFor(s1.ID, u.ID); c != own {
		t.Fatal("应优先使用专用账号")
	}
	if c := st.CredentialFor(s1.ID, ids.New()); c != def {
		t.Fatal("其他用户应使用默认账号")
	}
	st.RemoveServer(s1.ID)
	if len(st.Credentials) != 0 {
		t.Fatal("删除服务器时应删除其凭据")
	}
}
