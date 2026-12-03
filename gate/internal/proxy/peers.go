// Gate 进程在私有目录发布 Unix 套接字。排空期间仍可通过它管理本进程持有的会话。
package proxy

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"yunway/gate/internal/ids"
)

type OwnedSession struct {
	SessionInfo
	Owner string
}

type Peers struct {
	dir           string
	owner         string
	ln            net.Listener
	done          chan struct{}
	shortDir      string
	local         *Server
	stopReconcile chan struct{}
	reconciled    chan struct{}
}

type controlRequest struct {
	Action string
	ID     string
	Reason string
	UserID string
	Epoch  uint64
}
type controlReply struct {
	Sessions []SessionInfo
	Killed   bool
}

func OpenPeers(dataDir string, local *Server) (*Peers, error) {
	dir, err := filepath.Abs(filepath.Join(dataDir, "control"))
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	p := &Peers{dir: dir, owner: ids.New() + ".sock", done: make(chan struct{}), local: local,
		stopReconcile: make(chan struct{}), reconciled: make(chan struct{})}
	// sockaddr_un 限制路径长度。短别名仅用于本进程解析路径，套接字仍在共享目录里。
	if len(filepath.Join(dir, "."+p.owner)) > 100 {
		p.shortDir, err = os.MkdirTemp("/tmp", "yw-")
		if err != nil {
			return nil, err
		}
		p.dir = filepath.Join(p.shortDir, "ctl")
		if err := os.Symlink(dir, p.dir); err != nil {
			os.Remove(p.shortDir)
			return nil, err
		}
		defer func() {
			if p.ln == nil {
				os.RemoveAll(p.shortDir)
			}
		}()
	}
	// 监听就绪后才公布地址，避免其他进程把启动中的节点当作崩溃节点清理。
	tmp := filepath.Join(p.dir, "."+p.owner)
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: tmp, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, filepath.Join(p.dir, p.owner)); err != nil {
		ln.Close()
		return nil, err
	}
	p.ln = ln
	go func() {
		defer close(p.reconciled)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-p.stopReconcile:
				return
			case <-ticker.C:
				local.reconcileSuperseded()
			}
		}
	}()
	go func() {
		defer close(p.done)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go serveControl(conn, local)
		}
	}()
	return p, nil
}

func serveControl(conn net.Conn, local *Server) {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	var req controlRequest
	if json.NewDecoder(io.LimitReader(conn, 4096)).Decode(&req) != nil {
		return
	}
	var reply controlReply
	switch req.Action {
	case "list":
		reply.Sessions = local.Sessions()
	case "kill":
		reply.Killed = local.Kill(req.ID, req.Reason)
	case "supersede":
		local.closeSuperseded(map[string]uint64{req.UserID: req.Epoch})
	default:
		return
	}
	json.NewEncoder(conn).Encode(reply)
}

func (p *Peers) Close() {
	close(p.stopReconcile)
	<-p.reconciled
	os.Remove(filepath.Join(p.dir, p.owner))
	p.ln.Close()
	<-p.done
	if p.shortDir != "" {
		os.RemoveAll(p.shortDir)
	}
}

func (p *Peers) call(owner string, req controlRequest) (controlReply, error) {
	var reply controlReply
	path := filepath.Join(p.dir, owner)
	conn, err := net.DialTimeout("unix", path, time.Second)
	if refused(err) {
		// 每次启动生成新名字，崩溃留下的地址不会被复用。
		os.Remove(path)
		return reply, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return reply, nil
	}
	if err != nil {
		return reply, err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return reply, err
	}
	err = json.NewDecoder(conn).Decode(&reply)
	return reply, err
}

// wsaeconnrefused 是 Windows 的"连接被拒绝"（WSAECONNREFUSED）。Go 在 Windows 上不会把它当作
// syscall.ECONNREFUSED，所以单独判断，否则进程被强制结束后留下的套接字文件永远清不掉。
const wsaeconnrefused = syscall.Errno(10061)

// refused 表示套接字文件还在、但已经没有进程在监听（进程崩溃或被强制结束）。
func refused(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED) || (runtime.GOOS == "windows" && errors.Is(err, wsaeconnrefused))
}

func (p *Peers) Sessions() ([]OwnedSession, error) {
	entries, err := os.ReadDir(p.dir)
	if err != nil {
		return nil, err
	}
	var all []OwnedSession
	var failures []error
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") || !strings.HasSuffix(e.Name(), ".sock") {
			continue
		}
		reply, err := p.call(e.Name(), controlRequest{Action: "list"})
		if err != nil {
			failures = append(failures, err)
			continue
		}
		for _, s := range reply.Sessions {
			all = append(all, OwnedSession{SessionInfo: s, Owner: e.Name()})
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Start.After(all[j].Start) })
	return all, errors.Join(failures...)
}

func (p *Peers) Kill(s OwnedSession, reason string) (bool, error) {
	reply, err := p.call(s.Owner, controlRequest{Action: "kill", ID: s.ID, Reason: reason})
	return reply.Killed, err
}

// Supersede closes only older client epochs, even if notifications arrive out of order.
func (p *Peers) Supersede(userID string, epoch uint64) error {
	p.local.closeSuperseded(map[string]uint64{userID: epoch})
	entries, err := os.ReadDir(p.dir)
	if err != nil {
		return err
	}
	req := controlRequest{Action: "supersede", UserID: userID, Epoch: epoch}
	var wg sync.WaitGroup
	failures := make(chan error, len(entries))
	for _, e := range entries {
		name := e.Name()
		if name == p.owner || strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".sock") {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := p.call(name, req); err != nil {
				failures <- err
			}
		}()
	}
	wg.Wait()
	close(failures)
	var errs []error
	for err := range failures {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}
