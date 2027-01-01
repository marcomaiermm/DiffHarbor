package diff

import (
	"fmt"
	"regexp"
	"strings"
)

// Risk is a PR's class read from its diff alone, without a model: "risky" when a risky signal fires, "sensitive"
// when only sensitive ones do, else "low". The host reads it from the whole PR diff: nothing in the repo's
// review.json, ignore list or rules can lower it.
type Risk struct {
	Class   string   `json:"class"`
	Reasons []Reason `json:"reasons,omitempty"`
}

// Reason is one signal that fired and the path, or path:line, that fired it.
type Reason struct {
	Why string `json:"why"`
	At  string `json:"at"`
}

func (r Risk) String() string {
	var b strings.Builder
	b.WriteString(r.Class)
	for i, x := range r.Reasons {
		if i == 8 {
			fmt.Fprintf(&b, " and %d more", len(r.Reasons)-i)
			break
		}
		sep := ", "
		if i == 0 {
			sep = ": "
		}
		fmt.Fprintf(&b, "%s%s at %s", sep, x.Why, x.At)
	}
	return b.String()
}

// signal is a row of signals: a path it matches, or an added ('+') or removed ('-') line of a code or data file.
type signal struct {
	why   string
	risky bool
	path  *regexp.Regexp
	line  *regexp.Regexp
	and   *regexp.Regexp // the line must match this too
	not   *regexp.Regexp // and must not match this
	side  byte
	code  bool // a path row for code and data files only, not tests or docs
}

var (
	ciPath = regexp.MustCompile(`(^|/)\.(github|gitea|forgejo)/workflows/|(^|/)\.gitlab-ci\.ya?ml$|(^|/)\.gitlab/ci/|(^|/)action\.ya?ml$|(^|/)Jenkinsfile$|(^|/)\.circleci/|(^|/)azure-pipelines[^/]*\.ya?ml$|(^|/)\.(woodpecker|drone)(/|\.ya?ml$)|(^|/)bitbucket-pipelines\.yml$|(^|/)\.buildkite/`)
	// authWords are the words of a path that make it auth or permission code (authorAvatar.ts is not).
	authWords = map[string]bool{
		"auth": true, "oauth": true, "authn": true, "authz": true, "authentication": true, "authenticate": true,
		"authenticator": true, "authorization": true, "authorize": true, "authorizer": true, "login": true, "logout": true,
		"signin": true, "sso": true, "saml": true, "oidc": true, "openid": true, "jwt": true, "session": true,
		"sessions": true, "permission": true, "permissions": true, "rbac": true, "acl": true, "passport": true,
		"credential": true, "credentials": true, "password": true, "passwords": true, "passwd": true, "csrf": true,
		"crypto": true, "secret": true, "secrets": true, "vault": true,
	}
	camel   = regexp.MustCompile(`([a-z0-9])([A-Z])`)
	acronym = regexp.MustCompile(`([A-Z])([A-Z][a-z])`) // JWTMiddleware: JWT Middleware
	renamed = regexp.MustCompile(`(?m)^rename (?:from|to) (.+)$`)
	words   = regexp.MustCompile(`[a-z]+`)
)

// signals is every check Classify makes. A path row reads each changed or deleted path, a line row each changed line
// of a code or data file that isn't generated, vendored or a lockfile (Skipped).
var signals = []signal{
	{why: "CI workflow", path: ciPath},
	{why: "package manifest", path: regexp.MustCompile(`(^|/)(package\.json|go\.mod|Cargo\.toml|pyproject\.toml|requirements[^/]*\.txt|Pipfile|setup\.(py|cfg)|Gemfile|[^/]+\.gemspec|composer\.json|pom\.xml|(build|settings)\.gradle(\.kts)?|[^/]+\.csproj|Directory\.Packages\.props|mix\.exs|pubspec\.yaml|Package\.swift|deno\.jsonc?|\.npmrc|\.yarnrc(\.yml)?)$`)},
	{why: "lockfile", path: regexp.MustCompile(`(^|/)(package-lock\.json|npm-shrinkwrap\.json|yarn\.lock|pnpm-lock\.yaml|bun\.lockb?|go\.sum|Cargo\.lock|poetry\.lock|uv\.lock|Pipfile\.lock|Gemfile\.lock|composer\.lock|pubspec\.lock|mix\.lock|flake\.lock|gradle\.lockfile|packages\.lock\.json|Package\.resolved|\.terraform\.lock\.hcl)$`)},
	{why: "container build", path: regexp.MustCompile(`(?i)(^|/)(dockerfile|containerfile)(\.[\w-]+)?$|\.dockerfile$|(^|/)(docker-)?compose[^/]*\.ya?ml$|(^|/)\.dockerignore$`)},
	{why: "infrastructure", path: regexp.MustCompile(`(?i)\.(tf|tfvars|hcl|nomad)$|(^|/)(terraform|terragrunt|pulumi|ansible|helm|charts|k8s|kubernetes|kustomize|infra|infrastructure)/|(^|/)(chart|kustomization|pulumi[^/]*)\.ya?ml$|(^|/)cloud-init[^/]*$`)},
	{why: "AI agent prompt", path: regexp.MustCompile(`(?i)(^|/)(agents|claude|gemini)\.md$|(^|/)\.github/(copilot-instructions\.md|instructions/|prompts/|chatmodes/|agents/)|(^|/)\.(cursorrules|windsurfrules|clinerules)$|(^|/)\.(cursor|claude|windsurf|clinerules|continue|roo|kiro|gemini|codex|opencode)/|\.prompt(\.md)?$|(^|/)prompts?/|^review\.(json|ya?ml)$|(^|/)\.review/`)},
	{why: "database migration", risky: true, code: true, path: regexp.MustCompile(`(?i)(^|/)(migrations?|migrate|alembic|flyway)/|(^|/)db/changelog/|(^|/)schema\.prisma$`)},
	{why: "auth or permission code", risky: true, code: true}, // no path or line: authPath
	{
		why: "destructive SQL", risky: true, side: '+', line: regexp.MustCompile(`(?i)\b(drop\s+(table|database|schema|column|index|view|type|constraint)|truncate\s+table|alter\s+table\s+\S+\s+drop|delete\s+from)\s|\b(drop_?(table|column|index|collection)|remove_column)\b`),
		not: regexp.MustCompile(`(?i)\bdelete\s+from\s.*\bwhere\b`),
	}, // a DELETE with a WHERE deletes rows, not the table's
	{
		why: "SQL built from strings", risky: true, side: '+',
		line: regexp.MustCompile(`(?i)\b(select\s+(\*|[\w.,\s]+)\s+from\s+\w|insert\s+into\s+\w|update\s+\w+\s+set\s|delete\s+from\s+\w)`),
		and:  regexp.MustCompile("Sprintf\\(|[\"'`]\\s+%\\s*[\\w(]|[\"'`]\\s*\\+\\s*[\\w(]|[\\w)]\\s*\\+\\s*[\"'`]|\\$\\{|#\\{|\\bf[\"']|\\.format\\("), // a value in it, not one string joined to the next
	},
	{why: "hard-coded secret", risky: true, side: '+', line: regexp.MustCompile(`(?i)(api[_-]?key|secret[_-]?key|client[_-]?secret|access[_-]?token|auth[_-]?token|private[_-]?key|password|passwd|secret)["']?\s*(:=|=>|[:=])\s*["'][^"'\s$<{%][^"'\s]{7,}["']|-----BEGIN ([A-Z]+ )?PRIVATE KEY-----|\bAKIA[0-9A-Z]{16}\b|\bgh[pousr]_[A-Za-z0-9]{36}\b|\bxox[abprs]-[A-Za-z0-9-]{10,}`)},
	{why: "removed check", risky: true, side: '-', line: regexp.MustCompile(`(?i)\bverify(_?(sig|signature|token|jwt|hmac|password|webhook|auth|request|cert|origin)\w*)?\(|\bcheck_?(perm|auth|access|signature|sig|token|csrf|owner|role|admin|scope)\w*\(|\bensure_?(auth|admin|owner|perm|access)\w*\(|\brequire_?(auth|login|admin|role|perm|user|owner|scope)\w*|\bauthori[sz]e\w*\(|\bhas_?(perm|permission|role|access|scope)\w*\(|\bis_?(authenticated|authorized|admin|allowed|owner|member|logged_?in)\w*|\bcan_?(access|edit|delete|admin|manage|view|write|read)\w*\(|@(login_required|permission_required|pre_?authorize|secured|roles_allowed|authenticated|use_?guards)|hmac\.equal|compare_?digest|timingsafeequal|constanttimecompare|status_?(forbidden|unauthori[sz]ed)|\b(abort|status)\(\s*(401|403)\b`)},
	{why: "auth or secret keyword", line: regexp.MustCompile(`(?i)authori[sz]|authenticat|oauth|bearer\s|csrf|xsrf|\bjwt|\bcors\b|samesite|httponly|set-cookie|session_?id|bcrypt|argon2|scrypt|pbkdf2|\bhmac|api_?key|client_?secret|private_?key|access_?token|refresh_?token|password|passwd|secret|is_?admin|has_?role|\brbac\b|permission`)},
}

// Classify reads diff's paths and changed lines against signals. One reason per signal and file, at its first line.
func Classify(diff string) Risk {
	var risky, other []Reason
	seen := map[string]bool{}
	fire := func(s signal, p, at string) {
		if seen[s.why+"\x00"+p] {
			return
		}
		seen[s.why+"\x00"+p] = true
		if s.risky {
			risky = append(risky, Reason{s.why, at})
		} else {
			other = append(other, Reason{s.why, at})
		}
	}
	gen := map[string]bool{} // a file whose diff says it is generated: its lines are not read
	each(diff, newPath, func(p, f string) { gen[p] = generated.MatchString(f) })
	skipped := Skipped(diff)
	scanned := func(p string) bool {
		k := Kind(p)
		return (k == "code" || k == "data") && !skipped(p) && !gen[p]
	}
	paths := append(Paths(diff), Deleted(diff)...)
	for _, m := range renamed.FindAllStringSubmatch(diff, -1) { // a rename's old path, and a pure rename's new one
		paths = append(paths, m[1])
	}
	for _, p := range paths {
		for _, s := range signals {
			if (s.path != nil && s.path.MatchString(p) || s.path == nil && s.line == nil && authPath(p)) && (!s.code || scanned(p)) {
				fire(s, p, p)
			}
		}
	}
	added := map[string]int{} // a removed line the diff adds again, moved or reindented, removes nothing: one each
	EachLine(diff, func(at, l string) {
		if l[0] == '+' && scanned(at[:strings.LastIndexByte(at, ':')]) {
			added[strings.TrimSpace(l[1:])]++
		}
	})
	line := func(p, at, l string) {
		if l[0] == ' ' || !scanned(p) {
			return
		}
		t := strings.TrimSpace(l[1:])
		moved := l[0] == '-' && added[t] > 0
		if moved {
			added[t]--
		}
		for _, s := range signals {
			if s.line != nil && (s.side == 0 || s.side == l[0]) && s.line.MatchString(t) && (s.and == nil || s.and.MatchString(t)) &&
				(s.not == nil || !s.not.MatchString(t)) &&
				(s.side != '-' || !moved) {
				fire(s, p, at)
			}
		}
	}
	EachLine(diff, func(at, l string) { line(at[:strings.LastIndexByte(at, ':')], at, l) })
	EachDeleted(diff, func(p, f string) { // EachLine skips deleted files: their lines are at the path
		for l := range strings.SplitSeq(f[strings.Index(f+"\n@@", "\n@@"):], "\n") {
			if strings.HasPrefix(l, "-") {
				line(p, p, l)
			}
		}
	})
	r := Risk{Class: "low", Reasons: append(risky, other...)}
	switch {
	case len(risky) > 0:
		r.Class = "risky"
	case len(other) > 0:
		r.Class = "sensitive"
	}
	return r
}

// authPath is a path with a word of authWords, camelCase split: AuthService.java, oauth2/client.go, login.tsx.
func authPath(p string) bool {
	for _, w := range words.FindAllString(strings.ToLower(camel.ReplaceAllString(acronym.ReplaceAllString(p, "$1 $2"), "$1 $2")), -1) {
		if authWords[w] {
			return true
		}
	}
	return false
}
