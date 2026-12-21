package diff

import (
	"slices"
	"strings"
	"testing"
)

func TestClassify(t *testing.T) {
	file := func(p string, lines ...string) string {
		return "diff --git a/" + p + " b/" + p + "\nindex 1..2 100644\n--- a/" + p + "\n+++ b/" + p + "\n@@ -1,1 +1,1 @@\n" + strings.Join(lines, "\n") + "\n"
	}
	gone := func(p string, lines ...string) string {
		return "diff --git a/" + p + " b/" + p + "\ndeleted file mode 100644\n--- a/" + p + "\n+++ /dev/null\n@@ -1 +0,0 @@\n" + strings.Join(lines, "\n") + "\n"
	}
	for _, c := range []struct {
		name, diff string
		want       []string // why@at, the risky first
	}{
		{"ci", file(".github/workflows/ci.yml", "+  run: make"), []string{"CI workflow@.github/workflows/ci.yml"}},
		{"ci gitlab", file("ci/.gitlab-ci.yml", "+x"), []string{"CI workflow@ci/.gitlab-ci.yml"}},
		{"no ci", file("docs/workflows.md", "+x"), nil},
		{"manifest", file("web/package.json", "+x"), []string{"package manifest@web/package.json"}},
		{"no manifest", file("src/packages.ts", "+x"), nil},
		{"lockfile", file("pnpm-lock.yaml", "+  password: hunter2hunter2"), []string{"lockfile@pnpm-lock.yaml"}}, // its lines aren't read
		{"no lockfile", file("src/lock.go", "+x"), nil},
		{"container", file("deploy/Dockerfile.prod", "+FROM x"), []string{"container build@deploy/Dockerfile.prod"}},
		{"no container", file("src/dockerfile_parser.go", "+x"), nil},
		{"infra", file("infra/main.tf", "+x"), []string{"infrastructure@infra/main.tf"}},
		{"no infra", file("src/infrared.go", "+x"), nil},
		{"agent prompt", file("AGENTS.md", "+x"), []string{"AI agent prompt@AGENTS.md"}},
		{"agent rules", file(".cursor/rules/go.mdc", "+x"), []string{"AI agent prompt@.cursor/rules/go.mdc"}},
		{"review rules", file(".review/rules.md", "+x"), []string{"AI agent prompt@.review/rules.md"}},
		{"no agent prompt", file("src/agent.go", "+x"), nil},
		{"migration", file("db/migrations/001_init.sql", "+CREATE TABLE t (id int);"), []string{"database migration@db/migrations/001_init.sql"}},
		{"no migration", file("src/emigrate.go", "+x"), nil},
		{"no migration: test", file("db/migrations/up_test.go", "+x"), nil},
		{"no migration: app data", file("ui/WorkspaceMigrationDialog.tsx", "+x"), nil},
		{"auth", file("src/AuthService.java", "+x"), []string{"auth or permission code@src/AuthService.java"}},
		{"auth dir", file("pkg/oauth2/client.go", "+x"), []string{"auth or permission code@pkg/oauth2/client.go"}},
		{"no auth: author", file("src/authorAvatar.tsx", "+x"), nil},
		{"no auth: doc", file("docs/auth.md", "+x"), nil},
		{"no auth: test", file("src/auth_test.go", "+x"), nil},
		{"drop table", file("app/db.go", "+DROP TABLE users;"), []string{"destructive SQL@app/db.go:1"}},
		{"delete all", file("app/db.go", ` ctx`, `+	db.Exec("DELETE FROM sessions")`), []string{"destructive SQL@app/db.go:2"}},
		{"orm drop", file("app/m.py", `+    op.drop_column("users", "email")`), []string{"destructive SQL@app/m.py:1"}},
		{"no destructive: where", file("app/db.go", `+	db.Exec("DELETE FROM sessions WHERE expires < now()")`), nil},
		{"no destructive: removed", file("app/db.go", "-DROP TABLE users;"), nil},
		{"no destructive: test", file("app/db_test.go", "+DROP TABLE users;"), nil},
		{"sql concat", file("app/u.go", `+	db.Query("SELECT * FROM users WHERE id = " + id)`), []string{"SQL built from strings@app/u.go:1"}},
		{"sql sprintf", file("app/u.go", `+	q := fmt.Sprintf("SELECT name FROM users WHERE id = %s", id)`), []string{"SQL built from strings@app/u.go:1"}},
		{"sql f-string", file("app/u.py", `+    cur.execute(f"UPDATE users SET name = '{name}'")`), []string{"SQL built from strings@app/u.py:1"}},
		{"no sql: bound", file("app/u.go", `+	db.Query("SELECT * FROM users WHERE id = $1", id)`), nil},
		{"no sql: like", file("app/u.go", `+	db.Query("SELECT * FROM users WHERE name LIKE '%foo'")`), nil},
		{"no sql: two strings", file("app/u.js", `+  db.prepare("select id from nodes where kind = 'file'" +`), nil},
		{"no sql: prose", file("app/u.go", `+	log.Printf("selected %d from %s", n, src)`), nil},
		{"secret", file("app/c.go", `+	apiKey := "sk_live_abcdefgh1234"`), []string{"hard-coded secret@app/c.go:1", "auth or secret keyword@app/c.go:1"}},
		{"private key", file("app/k.go", "+-----BEGIN RSA PRIVATE KEY-----"), []string{"hard-coded secret@app/k.go:1"}},
		{"aws key", file("conf/app.yaml", "+aws: AKIAABCDEFGHIJKLMNOP"), []string{"hard-coded secret@conf/app.yaml:1"}},
		{"no secret: env", file("app/c.go", `+	apiKey := os.Getenv("API_KEY")`), []string{"auth or secret keyword@app/c.go:1"}},
		{"no secret: placeholder", file("conf/app.yaml", `+password: "${DB_PASSWORD}"`), []string{"auth or secret keyword@conf/app.yaml:1"}},
		{"no secret: test", file("app/c_test.go", `+	apiKey := "sk_live_abcdefgh1234"`), nil},
		{"removed verify", file("app/hook.go", " ctx", "-	if !verify(key, body, sig) {", "+	{"), []string{"removed check@app/hook.go:2"}},
		{"removed decorator", file("app/views.py", "-@login_required", " def index(request):"), []string{"removed check@app/views.py:1"}},
		{"removed status", file("app/h.js", "-  if (!user) return res.status(401).end()"), []string{"removed check@app/h.js:1"}},
		{"removed check in a deleted file", gone("app/guard.go", "-	if !user.IsAdmin {"), []string{"removed check@app/guard.go", "auth or secret keyword@app/guard.go"}},
		{"no removed check: moved", file("app/hook.go", "-	if !verify(key, body, sig) {", "+	if !verify(key, body, sig) {"), nil},
		{"no removed check: added", file("app/hook.go", "+	if !verify(key, body, sig) {"), nil},
		{"removed check: added to docs only", file("app/hook.go", "-	if !verify(key, body, sig) {") + file("docs/example.md", "+	if !verify(key, body, sig) {"), []string{"removed check@app/hook.go:1"}},
		{"removed check: one addition, two removals", file("app/a.go", "-	if !verify(key, body, sig) {") + file("app/b.go", "-	if !verify(key, body, sig) {", "+	if !verify(key, body, sig) {"), []string{"removed check@app/b.go:1"}}, // the first removal took the addition
		{"auth code: acronym", file("api/JWTMiddleware.go", "+x"), []string{"auth or permission code@api/JWTMiddleware.go"}},
		{"auth code: renamed away", "diff --git a/src/auth.go b/src/handler.go\nsimilarity index 90%\nrename from src/auth.go\nrename to src/handler.go\n--- a/src/auth.go\n+++ b/src/handler.go\n@@ -1,1 +1,1 @@\n-x\n+y\n", []string{"auth or permission code@src/auth.go"}},
		{"migration: pure rename", "diff --git a/schema.sql b/migrations/001_init.sql\nsimilarity index 100%\nrename from schema.sql\nrename to migrations/001_init.sql\n", []string{"database migration@migrations/001_init.sql"}},
		{"no sql: generated", file("app/q.go", "+// Code generated by sqlc. DO NOT EDIT.", `+	db.Query("SELECT * FROM users WHERE id = " + id)`), nil},
		{"no removed check: prose", file("app/r.go", "-	verifyFindings(cs)"), nil},
		{"keyword", file("app/s.go", "+	c.SameSite = http.SameSiteStrictMode"), []string{"auth or secret keyword@app/s.go:1"}},
		{"keyword removed", file("app/s.go", "-	if !checkCSRF(r) {"), []string{"removed check@app/s.go:1", "auth or secret keyword@app/s.go:1"}},
		{"no keyword", file("app/s.go", "+	name := author.Name"), nil},
		{"no keyword: context", file("app/s.go", " password := x", "+y"), nil},
	} {
		var got []string
		for _, r := range Classify(c.diff).Reasons {
			got = append(got, r.Why+"@"+r.At)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestClassifyClass(t *testing.T) {
	file := func(p, l string) string {
		return "diff --git a/" + p + " b/" + p + "\n--- a/" + p + "\n+++ b/" + p + "\n@@ -1 +1 @@\n" + l + "\n"
	}
	low, sens := file("src/a.go", "+x"), file("go.mod", "+require x v1")
	risky := file("app/db.go", "+DROP TABLE users;")
	for d, want := range map[string]string{low: "low", sens: "sensitive", low + sens + risky: "risky"} {
		if got := Classify(d).Class; got != want {
			t.Errorf("%q: %s, want %s", d, got, want)
		}
	}
	r := Classify(sens + risky + file("src/login.ts", "+x"))
	if s := r.String(); s != "risky: auth or permission code at src/login.ts, destructive SQL at app/db.go:1, package manifest at go.mod" {
		t.Errorf("String: %s", s)
	}
}
