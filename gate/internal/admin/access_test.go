package admin_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"yunway/gate/internal/testutil"
)

func (e *env) mutation(csrf, path string, form url.Values) string {
	e.t.Helper()
	form.Set("csrf", csrf)
	status, location, _ := e.post(path, form)
	if status != http.StatusSeeOther || strings.Contains(location, "err=") {
		e.t.Fatalf("POST %s returned %d %s", path, status, location)
	}
	return location
}

func (e *env) grantRevision(userID string) string {
	e.t.Helper()
	status, body := e.get("/admin/grants?user=" + userID)
	match := regexp.MustCompile(`name="revision" value="([a-f0-9]{64})"`).FindStringSubmatch(body)
	if status != http.StatusOK || len(match) != 2 {
		e.t.Fatal("grant form is missing its revision")
	}
	return match[1]
}

func (e *env) clientJSON(method, path, bearer, body string, wantStatus int, dst any) {
	e.t.Helper()
	r, err := http.NewRequest(method, e.ts.URL+path, strings.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}
	if bearer != "" {
		r.Header.Set("Authorization", "Bearer "+bearer)
	}
	r.Header.Set("Content-Type", "application/json")
	resp, err := e.ts.Client().Do(r) // Separate client, without the administrator's cookie.
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != wantStatus {
		e.t.Fatalf("%s %s status = %d, want %d", method, path, resp.StatusCode, wantStatus)
	}
	if dst != nil {
		if err := json.NewDecoder(resp.Body).Decode(dst); err != nil {
			e.t.Fatal(err)
		}
	}
}

func TestEffectiveGrantsReachClientServerList(t *testing.T) {
	e := newEnv(t)
	csrf := e.login("boss", "Boss-Pass-123")
	userPath := e.mutation(csrf, "/admin/users", url.Values{"username": {"access-fixture"}, "password": {"Local-Test-Pass-321"}})
	u := e.c.Store.Snapshot().UserByName("access-fixture")
	if u == nil || u.IsAdmin {
		t.Fatal("expected ordinary fixture user")
	}
	page := "/admin/grants?user=" + u.ID
	post := "/admin/users/" + u.ID + "/grants"
	if !strings.HasPrefix(userPath, "/admin/users/"+u.ID+"?") {
		t.Fatalf("creation location = %s", userPath)
	}
	var access struct {
		Token string `json:"access_token"`
	}
	e.clientJSON("POST", "/api/v1/login", "", `{"username":"access-fixture","password":"Local-Test-Pass-321"}`, 200, &access)
	assertList := func(ids ...string) {
		t.Helper()
		var response struct {
			Servers []struct {
				ID            string `json:"id"`
				HasCredential bool   `json:"has_credential"`
			} `json:"servers"`
		}
		e.clientJSON("GET", "/api/v1/servers", access.Token, "", http.StatusOK, &response)
		var seen []string
		for _, s := range response.Servers {
			seen = append(seen, s.ID)
			if !s.HasCredential {
				t.Fatalf("unexpected credential status for server %s", s.ID)
			}
		}
		if !slices.Equal(seen, ids) {
			t.Fatalf("client servers = %v, want %v", seen, ids)
		}
	}
	assertCount := func(want string) string {
		t.Helper()
		status, body := e.get(page)
		if status != http.StatusOK || !strings.Contains(body, `<output data-grant-count>`+want+`</output>`) {
			t.Fatalf("grants page: status %d, want effective count %s", status, want)
		}
		_, users := e.get("/admin/users")
		row := regexp.MustCompile(`(?s)<tr>\s*<td>.*?</tr>`).FindAllString(users, -1)
		for _, r := range row {
			if strings.Contains(r, `href="`+page+`"`) && strings.Contains(r, `>`+want+` 台</td>`) {
				return body
			}
		}
		t.Fatalf("user list has no linked row with %s effective servers", want)
		return ""
	}
	assertList()
	assertCount("0")
	addServer := func(name, address string) string {
		t.Helper()
		e.mutation(csrf, "/admin/servers", url.Values{"name": {name}, "address": {address}, "group": {"研发"}, "win_user": {"fixture"}, "win_password": {"Local-Windows-Test"}})
		return e.c.Store.Snapshot().ServerByName(name).ID
	}
	a, b := addServer("A", "192.0.2.10"), addServer("B", "192.0.2.11")
	if status, _, _ := e.post(post, url.Values{"group": {"研发"}}); status != http.StatusForbidden {
		t.Fatalf("grant mutation without CSRF status = %d", status)
	}
	assertList()
	if loc := e.mutation(csrf, post, url.Values{"revision": {e.grantRevision(u.ID)}, "group": {"研发", "研发"}, "server": {a, a, "unknown"}}); !strings.HasPrefix(loc, page+"&ok=") {
		t.Fatalf("grant save redirects to %s, want %s with feedback", loc, page)
	}
	if n := len(e.c.Store.Snapshot().GrantsOfUser(u.ID)); n != 2 {
		t.Fatalf("stored grants = %d, want one explicit and one group", n)
	}
	body := assertCount("2")
	for _, text := range []string{`value="研发" checked`, `value="` + a + `" data-server-group="研发" checked`, `value="` + b + `" data-server-group="研发">`, `data-inherited><span class="tag info">已由分组覆盖`} {
		if !strings.Contains(body, text) {
			t.Fatalf("grants page omits %q", text)
		}
	}
	assertList(a, b)
	bob := e.c.Store.Snapshot().UserByName("bob")
	if status, body := e.get("/admin/grants?user=" + bob.ID); status != 200 || !strings.Contains(body, `<output data-grant-count>0</output>`) {
		t.Fatal("another user's grants were affected")
	}
	if status, body := e.get("/admin/servers/new"); status != 200 || !strings.Contains(body, `<option value="研发" data-group-users="1">`) {
		t.Fatal("new server form did not report exactly one user with the group grant")
	}
	e.mutation(csrf, post, url.Values{"revision": {e.grantRevision(u.ID)}, "server": {a}})
	assertCount("1")
	assertList(a)
	e.mutation(csrf, post, url.Values{"revision": {e.grantRevision(u.ID)}, "group": {"研发"}, "server": {a}})
	fake := testutil.NewFakeWindows(t)
	c := addServer("C", fake.Addr)
	assertCount("3")
	assertList(a, b, c)
	e.clientJSON("POST", "/api/v1/servers/"+c+"/connect", access.Token, "", 200, nil)
	oldRevision := e.grantRevision(u.ID)
	e.mutation(csrf, post, url.Values{"revision": {oldRevision}})
	for _, rev := range []string{oldRevision, ""} {
		status, loc, _ := e.post(post, url.Values{"csrf": {csrf}, "revision": {rev}, "group": {"研发"}})
		if status != http.StatusSeeOther || !strings.Contains(loc, "err=") {
			t.Fatalf("stale or missing revision accepted: %d %s", status, loc)
		}
	}
	assertCount("0")
	assertList()
	if _, body := e.get("/admin/audit"); !strings.Contains(body, "admin.user.grants") {
		t.Fatal("grant saves were not audited")
	}
}

func TestServerCreationStoresDefaultCredentialInOneSubmission(t *testing.T) {
	e := newEnv(t)
	csrf := e.login("boss", "Boss-Pass-123")
	const fixturePassword = "only-for-test 123 "
	form := url.Values{"name": {"One step"}, "address": {"win.example"}, "win_user": {".\\fixture"}, "win_password": {fixturePassword}}
	loc := e.mutation(csrf, "/admin/servers", form)
	st := e.c.Store.Snapshot()
	srv := st.ServerByName("One step")
	if srv == nil || srv.Address != "win.example:3389" {
		t.Fatal("expected a server with the default RDP port")
	}
	cred := st.CredentialFor(srv.ID, "")
	if cred == nil || cred.Username != `.\fixture` || cred.Version != 1 {
		t.Fatal("default credential was not created in the same submission")
	}
	got, err := e.c.DecryptCredentialPassword(cred.ID, cred.PasswordEnc)
	if err != nil || got != fixturePassword || cred.PasswordEnc == fixturePassword {
		t.Fatal("password did not round-trip as encrypted, verbatim data")
	}
	for _, path := range []string{"/admin/servers/new", loc, "/admin/audit"} {
		code, body := e.get(path)
		if code != 200 || strings.Contains(body, fixturePassword) {
			t.Fatal("page failed or exposed the password")
		}
	}
	_, body := e.get("/admin/servers/new")
	if !strings.Contains(body, `name="win_user"`) || !strings.Contains(body, `name="win_password" type="password"`) {
		t.Fatal("creation form omits credentials")
	}
}

func TestServerCreationRejectsMissingCredentialWithoutPartialWrite(t *testing.T) {
	e := newEnv(t)
	csrf := e.login("boss", "Boss-Pass-123")
	for _, fields := range []url.Values{{}, {"win_user": {"fixture"}}, {"win_password": {"fixture only"}}} {
		fields.Set("csrf", csrf)
		fields.Set("name", "Incomplete")
		fields.Set("address", "win.example")
		status, loc, _ := e.post("/admin/servers", fields)
		if status != 303 || !strings.Contains(loc, "err=") || e.c.Store.Snapshot().ServerByName("Incomplete") != nil {
			t.Fatal("invalid credentials partially created a server")
		}
	}
}

func TestServerCreationPortsAndDetails(t *testing.T) {
	e := newEnv(t)
	csrf := e.login("boss", "Boss-Pass-123")
	if status, body := e.get("/admin/servers/new"); status != 200 || !strings.Contains(body, `name="port" type="number" value="3389"`) {
		t.Fatalf("new server form status %d; missing default port", status)
	}
	for _, tc := range []struct{ name, address, port, want string }{
		{"IPv6", "2001:db8::9", "3390", "[2001:db8::9]:3390"},
		{"IPv6 brackets", "[2001:db8::8]", "3391", "[2001:db8::8]:3391"},
		{"legacy", "[2001:db8::7]:3392", "", "[2001:db8::7]:3392"},
		{"legacy DNS", "host.example:3393", "", "host.example:3393"},
	} {
		form := url.Values{"name": {tc.name}, "address": {tc.address}, "win_user": {"fixture"}, "win_password": {"Local-Windows-Test"}}
		if tc.port != "" {
			form.Set("port", tc.port)
		}
		loc := e.mutation(csrf, "/admin/servers", form)
		s := e.c.Store.Snapshot().ServerByName(tc.name)
		if s == nil || s.Address != tc.want || !strings.HasPrefix(loc, "/admin/servers/"+s.ID+"?") || strings.Contains(loc, "#credentials") {
			t.Fatalf("%s: server = %+v, redirect = %s", tc.name, s, loc)
		}
		if status, body := e.get(loc); status != 200 || !strings.Contains(body, `id="credentials"`) {
			t.Fatalf("%s did not land on the server details", tc.name)
		}
	}
	for _, port := range []string{"", "0", "65536", "3389.5"} {
		_, loc, _ := e.post("/admin/servers", url.Values{"csrf": {csrf}, "name": {"invalid"}, "address": {"host.example"}, "port": {port}, "win_user": {"fixture"}, "win_password": {"Local-Windows-Test"}})
		if !strings.Contains(loc, "err=") || e.c.Store.Snapshot().ServerByName("invalid") != nil {
			t.Fatalf("invalid port %q accepted", port)
		}
	}
}

func TestUserCreationShowsGrantLinkWithoutPersistingSecretPage(t *testing.T) {
	e := newEnv(t)
	csrf := e.login("boss", "Boss-Pass-123")
	if status, body := e.get("/admin/users/new"); status != 200 || !strings.Contains(body, "普通用户") {
		t.Fatalf("user creation form status %d; missing ordinary user role", status)
	}
	status, _, body := e.post("/admin/users", url.Values{"csrf": {csrf}, "username": {"generated-access"}})
	u := e.c.Store.Snapshot().UserByName("generated-access")
	if status != 200 || u == nil || u.IsAdmin || !strings.Contains(body, `href="/admin/grants?user=`+u.ID+`"`) {
		t.Fatal("generated password result did not offer a direct grant link for the ordinary user")
	}
	password := regexp.MustCompile(`初始密码</div>\s*<code class="big">([^<]+)</code>`).FindStringSubmatch(body)
	if len(password) != 2 {
		t.Fatal("generated password missing from success page")
	}
	for _, path := range []string{"/admin/users/" + u.ID, "/admin/users", "/admin/grants?user=" + u.ID} {
		if status, body := e.get(path); status != 200 || strings.Contains(body, password[1]) {
			t.Fatalf("secret leaked or route failed: %s", path)
		}
	}
}
