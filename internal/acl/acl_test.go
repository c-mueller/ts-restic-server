package acl

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestDefaultFullAccess(t *testing.T) {
	e, err := New(FullAccess, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := e.Resolve([]string{"10.0.0.1"}, "/repo"); got != FullAccess {
		t.Errorf("got %v, want full-access", got)
	}
}

func TestDefaultDeny(t *testing.T) {
	e, err := New(Deny, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := e.Resolve([]string{"10.0.0.1"}, "/repo"); got != Deny {
		t.Errorf("got %v, want deny", got)
	}
}

func TestDefaultReadOnly(t *testing.T) {
	e, err := New(ReadOnly, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := e.Resolve([]string{"10.0.0.1"}, "/repo"); got != ReadOnly {
		t.Errorf("got %v, want read-only", got)
	}
}

func TestDefaultAppendOnly(t *testing.T) {
	e, err := New(AppendOnly, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := e.Resolve([]string{"10.0.0.1"}, "/repo"); got != AppendOnly {
		t.Errorf("got %v, want append-only", got)
	}
}

func TestExactPathMatch(t *testing.T) {
	e, err := New(Deny, []Rule{
		{Paths: []string{"/server-a"}, Identities: []string{"*"}, Permission: FullAccess},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.Resolve([]string{"10.0.0.1"}, "/server-a"); got != FullAccess {
		t.Errorf("exact match: got %v, want full-access", got)
	}
}

func TestSubPathMatch(t *testing.T) {
	e, err := New(Deny, []Rule{
		{Paths: []string{"/server-a"}, Identities: []string{"*"}, Permission: FullAccess},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.Resolve([]string{"10.0.0.1"}, "/server-a/sub"); got != FullAccess {
		t.Errorf("sub-path: got %v, want full-access", got)
	}
}

func TestNoMatchFallsToDefault(t *testing.T) {
	e, err := New(ReadOnly, []Rule{
		{Paths: []string{"/server-a"}, Identities: []string{"*"}, Permission: FullAccess},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.Resolve([]string{"10.0.0.1"}, "/other"); got != ReadOnly {
		t.Errorf("no match: got %v, want read-only (default)", got)
	}
}

func TestSegmentBoundary(t *testing.T) {
	e, err := New(Deny, []Rule{
		{Paths: []string{"/server-a"}, Identities: []string{"*"}, Permission: FullAccess},
	})
	if err != nil {
		t.Fatal(err)
	}
	// /server-ab should NOT match /server-a (segment boundary)
	if got := e.Resolve([]string{"10.0.0.1"}, "/server-ab"); got != Deny {
		t.Errorf("segment boundary: got %v, want deny", got)
	}
}

func TestWildcardIdentity(t *testing.T) {
	e, err := New(Deny, []Rule{
		{Paths: []string{"/repo"}, Identities: []string{"*"}, Permission: ReadOnly},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.Resolve([]string{"any-host"}, "/repo"); got != ReadOnly {
		t.Errorf("wildcard identity: got %v, want read-only", got)
	}
}

func TestSpecificIdentity(t *testing.T) {
	e, err := New(Deny, []Rule{
		{Paths: []string{"/repo"}, Identities: []string{"10.0.0.5"}, Permission: FullAccess},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.Resolve([]string{"10.0.0.5"}, "/repo"); got != FullAccess {
		t.Errorf("matching identity: got %v, want full-access", got)
	}
	if got := e.Resolve([]string{"10.0.0.6"}, "/repo"); got != Deny {
		t.Errorf("non-matching identity: got %v, want deny", got)
	}
}

func TestDeeperPathOverrides(t *testing.T) {
	e, err := New(Deny, []Rule{
		{Paths: []string{"/"}, Identities: []string{"*"}, Permission: ReadOnly},
		{Paths: []string{"/server-a"}, Identities: []string{"*"}, Permission: FullAccess},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.Resolve([]string{"10.0.0.1"}, "/server-a"); got != FullAccess {
		t.Errorf("deeper path: got %v, want full-access", got)
	}
	if got := e.Resolve([]string{"10.0.0.1"}, "/other"); got != ReadOnly {
		t.Errorf("shallow path: got %v, want read-only", got)
	}
}

func TestDenyIsAbsolute(t *testing.T) {
	e, err := New(ReadOnly, []Rule{
		{Paths: []string{"/secret"}, Identities: []string{"*"}, Permission: FullAccess},
		{Paths: []string{"/secret"}, Identities: []string{"*"}, Permission: Deny},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.Resolve([]string{"10.0.0.1"}, "/secret"); got != Deny {
		t.Errorf("deny absolute: got %v, want deny", got)
	}
}

func TestDenyIsAbsolute_AnyOrder(t *testing.T) {
	e, err := New(ReadOnly, []Rule{
		{Paths: []string{"/secret"}, Identities: []string{"*"}, Permission: Deny},
		{Paths: []string{"/secret"}, Identities: []string{"*"}, Permission: FullAccess},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.Resolve([]string{"10.0.0.1"}, "/secret"); got != Deny {
		t.Errorf("deny listed first: got %v, want deny", got)
	}
}

func TestDeleteRepo_RespectsRulesBelow(t *testing.T) {
	e, err := New(Deny, []Rule{
		{Paths: []string{"/"}, Identities: []string{"admin"}, Permission: FullAccess},
		{Paths: []string{"/team"}, Identities: []string{"team"}, Permission: FullAccess},
		{Paths: []string{"/team/archive"}, Identities: []string{"team"}, Permission: AppendOnly},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		id, path string
		want     bool
	}{
		{"team", "/team", false},
		{"team", "/TEAM", false},
		{"team", "/team/other", true},
		{"team", "/team/archive", false},
		{"team", "/", false},
		{"admin", "/team", true},
		{"admin", "/", true},
	} {
		if got := e.Allowed([]string{tt.id}, tt.path, OpDeleteRepo); got != tt.want {
			t.Errorf("%s deletes %s: got %v, want %v", tt.id, tt.path, got, tt.want)
		}
	}
}

func TestResolve_OtherSpellingsGiveNoMore(t *testing.T) {
	e, err := New(ReadOnly, []Rule{
		{Paths: []string{"/private-data", "/caf\u00e9", "/stra\u00dfe"}, Identities: []string{"*"}, Permission: Deny},
		{Paths: []string{"/Host-A", "/host~1"}, Identities: []string{"host-a"}, Permission: FullAccess},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		path string
		want Permission
	}{
		{"/private-data", Deny},
		{"/Private-Data/sub", Deny},
		{"/private-data.", Deny},
		{"/private-data ", Deny},
		{"/private-data::$INDEX_ALLOCATION", Deny},
		{"/private-\u200bdata", Deny},
		{"/private-\ufe0fdata", Deny},
		{"/PRIVAT~1", Deny},
		{"/cafe\u0301", Deny},
		{"/STRASSE", Deny},
		{"/Host-A", FullAccess},
		{"/host-a", ReadOnly},
		{"/host~1", FullAccess},
		{"/other", ReadOnly},
		{"/other/PRIVAT~1", ReadOnly},
		{"/Host-A/LONGNA~1", FullAccess},
	} {
		if got := e.Resolve([]string{"host-a"}, tt.path); got != tt.want {
			t.Errorf("%q: got %v, want %v", tt.path, got, tt.want)
		}
	}
}

func TestResolve_UnknownNameGivesNoMore(t *testing.T) {
	e, err := New(ReadOnly, []Rule{
		{Paths: []string{"/"}, Identities: []string{"tag:untrusted", "laptop"}, Permission: Deny},
		{Paths: []string{"/nas"}, Identities: []string{"10.0.0.1"}, Permission: FullAccess},
		{Paths: []string{"/nas"}, Identities: []string{"10.0.0.9"}, Permission: Deny},
		{Paths: []string{"/pc"}, Identities: []string{"pc"}, Permission: FullAccess},
		{Paths: []string{"/ts"}, Identities: []string{"*"}, Permission: FullAccess},
		{Paths: []string{"/ts"}, Identities: []string{"100.64.0.1"}, Permission: Deny},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		ids  []string
		path string
		want Permission
	}{
		{[]string{"10.0.0.1"}, "/x", ReadOnly},
		{[]string{"10.0.0.1", UnknownName}, "/x", Deny},
		{[]string{"10.0.0.1", UnknownName}, "/nas", FullAccess},
		{[]string{"10.0.0.1", UnknownName}, "/pc", Deny},
		{[]string{"10.0.0.1", UnknownName}, "/ts", FullAccess},
		{[]string{"100.64.0.2", UnknownName}, "/ts", FullAccess},
		{[]string{"fd7a:115c:a1e0::1"}, "/ts", FullAccess},
		{[]string{"fd7a:115c:a1e0::1", UnknownName}, "/ts", Deny}, // could be the same node
	} {
		if got := e.Resolve(tt.ids, tt.path); got != tt.want {
			t.Errorf("%v on %s: got %v, want %v", tt.ids, tt.path, got, tt.want)
		}
	}
}

func TestResolve_UnknownNameOnOtherSpelling(t *testing.T) {
	e, err := New(FullAccess, []Rule{{Paths: []string{"/private"}, Identities: []string{"laptop"}, Permission: Deny}})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.Resolve([]string{"10.0.0.1", UnknownName}, "/Private"); got != Deny {
		t.Errorf("got %v, want deny", got)
	}
}

func TestHighestPermissionWins(t *testing.T) {
	e, err := New(Deny, []Rule{
		{Paths: []string{"/repo"}, Identities: []string{"*"}, Permission: ReadOnly},
		{Paths: []string{"/repo"}, Identities: []string{"*"}, Permission: FullAccess},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.Resolve([]string{"10.0.0.1"}, "/repo"); got != FullAccess {
		t.Errorf("highest perm: got %v, want full-access", got)
	}
}

func TestAppendOnlyLockSemantics(t *testing.T) {
	e, err := New(Deny, []Rule{
		{Paths: []string{"/repo"}, Identities: []string{"*"}, Permission: AppendOnly},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !e.Allowed([]string{"10.0.0.1"}, "/repo", OpRead) {
		t.Error("append-only should allow read")
	}
	if !e.Allowed([]string{"10.0.0.1"}, "/repo", OpWrite) {
		t.Error("append-only should allow write")
	}
	if e.Allowed([]string{"10.0.0.1"}, "/repo", OpDelete) {
		t.Error("append-only should deny delete")
	}
}

func TestReadOnlyBlocksWrite(t *testing.T) {
	e, err := New(Deny, []Rule{
		{Paths: []string{"/repo"}, Identities: []string{"*"}, Permission: ReadOnly},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !e.Allowed([]string{"10.0.0.1"}, "/repo", OpRead) {
		t.Error("read-only should allow read")
	}
	if e.Allowed([]string{"10.0.0.1"}, "/repo", OpWrite) {
		t.Error("read-only should deny write")
	}
	if e.Allowed([]string{"10.0.0.1"}, "/repo", OpDelete) {
		t.Error("read-only should deny delete")
	}
}

func TestDenyBlocksAll(t *testing.T) {
	e, err := New(FullAccess, []Rule{
		{Paths: []string{"/repo"}, Identities: []string{"*"}, Permission: Deny},
	})
	if err != nil {
		t.Fatal(err)
	}
	if e.Allowed([]string{"10.0.0.1"}, "/repo", OpRead) {
		t.Error("deny should block read")
	}
	if e.Allowed([]string{"10.0.0.1"}, "/repo", OpWrite) {
		t.Error("deny should block write")
	}
	if e.Allowed([]string{"10.0.0.1"}, "/repo", OpDelete) {
		t.Error("deny should block delete")
	}
}

func TestEmptyRepoPath(t *testing.T) {
	e, err := New(Deny, []Rule{
		{Paths: []string{"/"}, Identities: []string{"*"}, Permission: ReadOnly},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.Resolve([]string{"10.0.0.1"}, ""); got != ReadOnly {
		t.Errorf("empty path: got %v, want read-only", got)
	}
}

func TestMultiplePathsPerRule(t *testing.T) {
	e, err := New(Deny, []Rule{
		{Paths: []string{"/repo-a", "/repo-b"}, Identities: []string{"*"}, Permission: FullAccess},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.Resolve([]string{"10.0.0.1"}, "/repo-a"); got != FullAccess {
		t.Errorf("repo-a: got %v, want full-access", got)
	}
	if got := e.Resolve([]string{"10.0.0.1"}, "/repo-b"); got != FullAccess {
		t.Errorf("repo-b: got %v, want full-access", got)
	}
}

func TestMultipleIdentitiesPerRule(t *testing.T) {
	e, err := New(Deny, []Rule{
		{Paths: []string{"/repo"}, Identities: []string{"10.0.0.1", "10.0.0.2"}, Permission: FullAccess},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.Resolve([]string{"10.0.0.1"}, "/repo"); got != FullAccess {
		t.Errorf("identity 1: got %v, want full-access", got)
	}
	if got := e.Resolve([]string{"10.0.0.2"}, "/repo"); got != FullAccess {
		t.Errorf("identity 2: got %v, want full-access", got)
	}
	if got := e.Resolve([]string{"10.0.0.3"}, "/repo"); got != Deny {
		t.Errorf("identity 3: got %v, want deny", got)
	}
}

func TestParsePermissionValid(t *testing.T) {
	cases := []struct {
		input string
		want  Permission
	}{
		{"deny", Deny},
		{"read-only", ReadOnly},
		{"append-only", AppendOnly},
		{"full-access", FullAccess},
		{"DENY", Deny},
		{"Full-Access", FullAccess},
	}
	for _, tc := range cases {
		got, err := ParsePermission(tc.input)
		if err != nil {
			t.Errorf("ParsePermission(%q): unexpected error: %v", tc.input, err)
		}
		if got != tc.want {
			t.Errorf("ParsePermission(%q) = %v, want %v", tc.input, got, tc.want)
		}
	}
}

func TestParsePermissionInvalid(t *testing.T) {
	_, err := ParsePermission("invalid")
	if err == nil {
		t.Error("expected error for invalid permission string")
	}
}

func TestEngineValidationEmptyPaths(t *testing.T) {
	_, err := New(Deny, []Rule{
		{Paths: nil, Identities: []string{"*"}, Permission: FullAccess},
	})
	if err == nil {
		t.Error("expected error for empty paths")
	}
}

func TestEngineValidationEmptyIdentities(t *testing.T) {
	_, err := New(Deny, []Rule{
		{Paths: []string{"/repo"}, Identities: nil, Permission: FullAccess},
	})
	if err == nil {
		t.Error("expected error for empty identities")
	}
}

func TestPathNormalization(t *testing.T) {
	// Paths without leading "/" should be normalized
	e, err := New(Deny, []Rule{
		{Paths: []string{"server-a"}, Identities: []string{"*"}, Permission: FullAccess},
	})
	if err != nil {
		t.Fatal(err)
	}
	// RepoPrefix provides paths without leading /
	if got := e.Resolve([]string{"10.0.0.1"}, "server-a"); got != FullAccess {
		t.Errorf("normalized path: got %v, want full-access", got)
	}
}

func TestRootRuleMatchesAll(t *testing.T) {
	e, err := New(Deny, []Rule{
		{Paths: []string{"/"}, Identities: []string{"*"}, Permission: ReadOnly},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.Resolve([]string{"10.0.0.1"}, "/anything/deep/path"); got != ReadOnly {
		t.Errorf("root rule: got %v, want read-only", got)
	}
}

func TestFullAccessAllowsAll(t *testing.T) {
	e, err := New(Deny, []Rule{
		{Paths: []string{"/repo"}, Identities: []string{"*"}, Permission: FullAccess},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !e.Allowed([]string{"10.0.0.1"}, "/repo", OpRead) {
		t.Error("full-access should allow read")
	}
	if !e.Allowed([]string{"10.0.0.1"}, "/repo", OpWrite) {
		t.Error("full-access should allow write")
	}
	if !e.Allowed([]string{"10.0.0.1"}, "/repo", OpDelete) {
		t.Error("full-access should allow delete")
	}
}

func TestPermissionString(t *testing.T) {
	cases := []struct {
		p    Permission
		want string
	}{
		{Deny, "deny"},
		{ReadOnly, "read-only"},
		{AppendOnly, "append-only"},
		{FullAccess, "full-access"},
		{Permission(99), "unknown(99)"},
	}
	for _, tc := range cases {
		if got := tc.p.String(); got != tc.want {
			t.Errorf("Permission(%d).String() = %q, want %q", int(tc.p), got, tc.want)
		}
	}
}

func TestMultiIdentityResolution(t *testing.T) {
	e, err := New(Deny, []Rule{
		{Paths: []string{"/server-a"}, Identities: []string{"server"}, Permission: FullAccess},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Request carries IP + FQDN + short hostname; rule matches on short hostname
	ids := []string{"100.64.0.1", "server.zuul.ts.net", "server"}
	if got := e.Resolve(ids, "/server-a"); got != FullAccess {
		t.Errorf("multi-identity match: got %v, want full-access", got)
	}
	// IP-only should not match
	if got := e.Resolve([]string{"100.64.0.1"}, "/server-a"); got != Deny {
		t.Errorf("ip-only should not match: got %v, want deny", got)
	}
}

func BenchmarkResolve(b *testing.B) {
	rules := make([]Rule, 30)
	for i := range rules {
		rules[i] = Rule{
			Paths:      []string{fmt.Sprintf("/host-%d", i)},
			Identities: []string{fmt.Sprintf("10.0.0.%d", i)},
			Permission: FullAccess,
		}
	}
	e, err := New(ReadOnly, rules)
	if err != nil {
		b.Fatal(err)
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		e.Resolve([]string{"10.0.0.15"}, "/host-15/backup")
	}
}

func TestResolve_LongPathIsCheap(t *testing.T) {
	e, err := New(Deny, []Rule{{Paths: []string{"/a"}, Identities: []string{"host"}, Permission: FullAccess}})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	e.Allowed([]string{"other"}, strings.Repeat("/a", 10_000), OpRead)
	if d := time.Since(start); d > time.Second {
		t.Errorf("a path of 20 KB took %v", d)
	}
}

func TestMatchIdentity_LetterCase(t *testing.T) {
	for _, tt := range []struct {
		rule, client string
		want         bool
	}{
		{"nas.home.arpa", "NAS.home.arpa", true},
		{"Alice@Example.com", "alice@example.com", true},
		{"nas.home.arpa", "nas2.home.arpa", false},
		{"tag:server", "tag:server", true},
		{"tag:server", "tag:Server", false},
		{"Tag:server", "tag:server", false},
	} {
		if got := matchIdentity([]string{tt.rule}, []string{"10.0.0.1", tt.client}); got != tt.want {
			t.Errorf("rule %q, client %q: match = %v, want %v", tt.rule, tt.client, got, tt.want)
		}
	}
}

func TestResolve_AddressForms(t *testing.T) {
	for _, id := range []string{"FD7A:115C:A1E0::1", "fd7a:115c:a1e0:0:0:0:0:1", "::ffff:10.0.0.1"} {
		e, err := New(FullAccess, []Rule{{Paths: []string{"/"}, Identities: []string{id}, Permission: Deny}})
		if err != nil {
			t.Fatal(err)
		}
		if got := e.Resolve([]string{"fd7a:115c:a1e0::1", "10.0.0.1"}, "/"); got != Deny {
			t.Errorf("rule on %s: got %v, want deny", id, got)
		}
	}
}
