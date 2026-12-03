package api

import (
	"reflect"
	"testing"

	"yunway/gate/internal/proxy"
	"yunway/gate/internal/store"
)

func TestConnectedColleagues(t *testing.T) {
	state := &store.State{Users: []*store.User{
		{ID: "a", Username: "alice", DisplayName: "小明"},
		{ID: "b", Username: "bob"},
	}}
	granted := []*store.Server{{ID: "shared"}, {ID: "idle"}}
	var online []proxy.OwnedSession
	for _, pair := range [][2]string{{"shared", "a"}, {"private", "a"}, {"shared", "b"}, {"shared", "a"}, {"idle", "viewer"}} {
		online = append(online, proxy.OwnedSession{SessionInfo: proxy.SessionInfo{ServerID: pair[0], UserID: pair[1]}})
	}
	got := connectedColleagues(state, "viewer", granted, online)
	want := map[string][]string{"shared": {"bob", "小明"}, "idle": {}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("connected colleagues = %#v, want %#v", got, want)
	}
}
