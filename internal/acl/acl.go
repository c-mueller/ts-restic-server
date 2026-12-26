package acl

import (
	"fmt"
	"net/netip"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
	"tailscale.com/net/tsaddr"
)

// Permission represents an access level for a repository path.
type Permission int

const (
	Deny       Permission = 0
	ReadOnly   Permission = 1
	AppendOnly Permission = 2
	FullAccess Permission = 3
)

func (p Permission) String() string {
	switch p {
	case Deny:
		return "deny"
	case ReadOnly:
		return "read-only"
	case AppendOnly:
		return "append-only"
	case FullAccess:
		return "full-access"
	default:
		return fmt.Sprintf("unknown(%d)", int(p))
	}
}

// ParsePermission converts a string to a Permission value.
func ParsePermission(s string) (Permission, error) {
	switch strings.ToLower(s) {
	case "deny":
		return Deny, nil
	case "read-only":
		return ReadOnly, nil
	case "append-only":
		return AppendOnly, nil
	case "full-access":
		return FullAccess, nil
	default:
		return Deny, fmt.Errorf("invalid permission %q: must be deny, read-only, append-only, or full-access", s)
	}
}

// OperationType represents the kind of operation being performed.
type OperationType int

const (
	OpRead       OperationType = iota
	OpWrite                    // includes lock deletion and blob creation
	OpDelete                   // blob deletion (blocked in append-only)
	OpDeleteRepo               // repository deletion, removes everything below the path too
)

// UnknownName is the identity of a client whose name lookup failed. Rules on
// names then count only where they give less.
const UnknownName = "?"

// Rule defines an ACL rule matching identities to paths with a permission level.
type Rule struct {
	Paths      []string
	Identities []string
	Permission Permission
}

// Engine evaluates ACL rules to determine whether an operation is allowed.
type Engine struct {
	defaultPerm Permission
	rules       []Rule
	folded      []Rule // rules with folded paths
}

// New creates an ACL engine with the given default permission and rules.
// Rule paths are normalized to always start with "/".
func New(defaultPerm Permission, rules []Rule) (*Engine, error) {
	for i, r := range rules {
		if len(r.Paths) == 0 {
			return nil, fmt.Errorf("acl rule %d: paths must not be empty", i)
		}
		if len(r.Identities) == 0 {
			return nil, fmt.Errorf("acl rule %d: identities must not be empty", i)
		}
		// Normalize paths to start with /
		for j, p := range r.Paths {
			rules[i].Paths[j] = normalizePath(p)
		}
		// Clients have their address in its canonical form
		for j, id := range r.Identities {
			if addr, err := netip.ParseAddr(id); err == nil {
				rules[i].Identities[j] = addr.Unmap().String()
			}
		}
	}
	folded := slices.Clone(rules)
	for i, r := range folded {
		folded[i].Paths = make([]string, len(r.Paths))
		for j, p := range r.Paths {
			folded[i].Paths[j] = fold(p)
		}
	}
	return &Engine{defaultPerm: defaultPerm, rules: rules, folded: folded}, nil
}

// Resolve returns the effective permission for the given identities and repo path.
// identities is typically [IP, FQDN, shortHostname] as resolved by the identity middleware.
//
// Cascade logic:
//  1. Collect all rules matching any identity and path (segment-boundary prefix match).
//  2. Group by matched path depth (number of segments). Deepest match wins.
//  3. At the deepest level: if any rule is Deny, result is Deny.
//     Otherwise, the highest permission wins.
//  4. No match → default permission.
//
// Some storage opens the same directory under several spellings, so the
// cascade also runs on folded paths. The lower result counts: another spelling
// never gives more than the literal path.
func (e *Engine) Resolve(identities []string, repoPath string) Permission {
	repoPath = normalizePath(repoPath)
	folded := fold(repoPath)
	resolve := func(ids []string) Permission {
		return min(e.cascade(e.rules, ids, repoPath), e.cascade(e.folded, ids, folded))
	}

	perm := resolve(identities)
	if slices.Contains(identities, UnknownName) {
		for _, rule := range e.folded {
			if !slices.ContainsFunc(rule.Paths, func(p string) bool { _, ok := matchPath(p, folded); return ok }) {
				continue
			}
			for _, id := range rule.Identities {
				if mayHave(identities, id) {
					perm = min(perm, resolve(append(slices.Clone(identities), id)))
				}
			}
		}
	}

	// A short name may be any directory next to it, unless a rule names it.
	segments := strings.Split(repoPath, "/")
	for i, seg := range segments {
		if shortName.MatchString(path.Base(fold(seg))) && !e.inRule(fold(strings.Join(segments[:i+1], "/"))) {
			return min(perm, e.lowest(identities, strings.Join(segments[:i], "/")))
		}
	}
	return perm
}

// mayHave reports whether a client whose name lookup failed could have the
// identity id: any name, and the other address of its Tailscale node.
func mayHave(identities []string, id string) bool {
	addr, err := netip.ParseAddr(id)
	if err != nil {
		return true
	}
	return tsaddr.IsTailscaleIP(addr) && slices.ContainsFunc(identities, func(own string) bool {
		client, err := netip.ParseAddr(own)
		return err == nil && tsaddr.IsTailscaleIP(client) && client.Is4() != addr.Is4()
	})
}

// lowest returns the lowest permission on repoPath and on every rule path below it.
func (e *Engine) lowest(identities []string, repoPath string) Permission {
	perm := e.Resolve(identities, repoPath)
	folded := fold(repoPath)
	for i, rule := range e.folded {
		for j, p := range rule.Paths {
			if _, below := matchPath(folded, p); below && p != folded {
				perm = min(perm, e.Resolve(identities, e.rules[i].Paths[j]))
			}
		}
	}
	return perm
}

// inRule reports whether a rule path is the folded path or lies below it.
func (e *Engine) inRule(folded string) bool {
	return slices.ContainsFunc(e.folded, func(r Rule) bool {
		return slices.ContainsFunc(r.Paths, func(p string) bool {
			_, ok := matchPath(folded, p)
			return ok
		})
	})
}

func (e *Engine) cascade(rules []Rule, identities []string, repoPath string) Permission {
	bestDepth := -1
	var permsAtBest []Permission

	for _, rule := range rules {
		if !matchIdentity(rule.Identities, identities) {
			continue
		}
		for _, rulePath := range rule.Paths {
			depth, ok := matchPath(rulePath, repoPath)
			if !ok {
				continue
			}
			if depth > bestDepth {
				bestDepth = depth
				permsAtBest = permsAtBest[:0]
				permsAtBest = append(permsAtBest, rule.Permission)
			} else if depth == bestDepth {
				permsAtBest = append(permsAtBest, rule.Permission)
			}
		}
	}

	if bestDepth < 0 {
		return e.defaultPerm
	}

	// Deny is absolute at the deepest matching level
	if slices.Contains(permsAtBest, Deny) {
		return Deny
	}
	return slices.Max(permsAtBest)
}

// Allowed checks whether the given operation is permitted for the identities and path.
func (e *Engine) Allowed(identities []string, repoPath string, op OperationType) bool {
	perm := e.Resolve(identities, repoPath)
	switch op {
	case OpRead:
		return perm >= ReadOnly
	case OpWrite:
		return perm >= AppendOnly
	case OpDelete:
		return perm >= FullAccess
	case OpDeleteRepo:
		return e.lowest(identities, repoPath) >= FullAccess
	default:
		return false
	}
}

// normalizePath ensures a path starts with "/" and has no empty segments.
func normalizePath(p string) string {
	return "/" + strings.Join(strings.FieldsFunc(p, func(r rune) bool { return r == '/' }), "/")
}

// shortName matches the 8.3 names under which NTFS and Samba (with its default
// mangling method) also open a directory with a longer name.
var shortName = regexp.MustCompile(`^([^.]{1,6}~[0-9]{1,6}|[^.]{6}~[0-9a-z])(\.[^.]{0,3})?$`)

// fold maps the spellings of a path that some storage takes for the same
// directory to one: letter case and Unicode form (SMB, NTFS, APFS, WebDAV
// servers), invisible characters (HFS+, ext4 with casefold), trailing dots and
// spaces and stream suffixes (NTFS).
func fold(p string) string {
	p = strings.Map(func(r rune) rune {
		if unicode.In(r, unicode.Cf, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point) {
			return -1
		}
		return r
	}, p)
	p = norm.NFC.String(cases.Fold().String(strings.ToUpper(norm.NFD.String(p))))
	segments := strings.Split(p, "/")
	for i, seg := range segments {
		seg, _, _ = strings.Cut(seg, ":")
		segments[i] = strings.TrimRight(seg, ". ")
	}
	return normalizePath(strings.Join(segments, "/"))
}

// segmentCount returns the number of path segments (root "/" = 0).
func segmentCount(p string) int {
	p = strings.Trim(p, "/")
	if p == "" {
		return 0
	}
	return strings.Count(p, "/") + 1
}

// matchPath checks if rulePath is a segment-boundary prefix of reqPath.
// Returns the depth (segment count) of the rule path and whether it matched.
// "/server-a" matches "/server-a" and "/server-a/sub" but NOT "/server-ab".
func matchPath(rulePath, reqPath string) (int, bool) {
	if rulePath == "/" {
		return 0, true
	}
	if reqPath == rulePath {
		return segmentCount(rulePath), true
	}
	if strings.HasPrefix(reqPath, rulePath+"/") {
		return segmentCount(rulePath), true
	}
	return 0, false
}

// matchIdentity checks if any of the rule's identities match any of the request identities.
// "*" matches any identity. Letter case counts only in tags: DNS and logins ignore it.
func matchIdentity(ruleIdentities []string, requestIdentities []string) bool {
	for _, ri := range ruleIdentities {
		if ri == "*" {
			return true
		}
		for _, id := range requestIdentities {
			if ri == id || (strings.EqualFold(ri, id) && !strings.HasPrefix(id, "tag:")) {
				return true
			}
		}
	}
	return false
}
