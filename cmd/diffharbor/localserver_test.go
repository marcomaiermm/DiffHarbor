package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeDocker is a docker on PATH that keeps a file per container in $FAKE, its answer to inspect, and logs its argv.
// $FAKE/crash makes the next run a container that isn't running, $FAKE/loggedin a ChatGPT login.
const fakeDocker = `#!/bin/sh
cd "$FAKE" || exit 9
echo "$*" >> argv
gone() { echo "Error: No such container: $1" >&2; exit 1; }
last() { for a; do :; done; echo "$a"; }
json() { printf '[{"State":{"Running":%s},"RestartCount":0,"Config":{"Image":"img","Env":["PATH=/bin"],"Labels":{"dev.diffharbor.local":"1"}},"HostConfig":{"PortBindings":{"3000/tcp":[{"HostPort":"%s"}]}}}]' "$1" "$PORT"; }
case "$1" in
container) cat "c-$3" 2>/dev/null || gone "$3" ;;
image) [ -e here ] ;;
pull) [ ! -e offline ] ;;
rename) mv "c-$2" "c-$3" ;;
rm) [ -e stuck ] && { echo "Error: device busy" >&2; exit 1; }; f="c-$(last "$@")"; [ -e "$f" ] || gone "$f"; rm "$f" ;;
run) if [ -e crash ]; then json false > c-diffharbor-local; else json true > c-diffharbor-local; fi
  while [ "$1" != --env-file ]; do shift; done; cp "$2" envfile ;;
logs) echo "fatal: bad key sk-secret-1234" >&2 ;;
exec) case "$*" in *cli-token) echo tok ;; *auth.json) [ -e loggedin ] ;; esac ;;
volume) v="v-$(last "$@")"; [ "$2" = create ] && { echo 1 > "$v"; exit; }; [ -e "$v" ] || { echo "Error: no such volume $v" >&2; exit 1; }
  if [ "$2" = inspect ]; then [ ! -e busy ] && cat "$v"; else rm "$v"; fi ;;
esac
`

// fakeRuntime puts fakeDocker, and no podman, on PATH, with a server on the returned port, and gives the user an
// empty config dir and no model keys.
func fakeRuntime(t *testing.T) (string, localServer) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/cli" && r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"api":1}`))
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	bin, dir := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(fakeDocker), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"cat", "mv", "rm", "cp"} {
		for _, d := range []string{"/bin/", "/usr/bin/"} {
			if _, err := os.Stat(d + tool); err == nil {
				_ = os.Symlink(d+tool, filepath.Join(bin, tool))
			}
		}
	}
	t.Setenv("PATH", bin)
	t.Setenv("FAKE", dir)
	t.Setenv("PORT", u.Port())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir()) // macOS's config dir
	t.Setenv("DIFFHARBOR_IMAGE", "")
	for k := range localEnv() {
		t.Setenv(k, "")
	}
	return dir, localServer{Runtime: "docker", Port: port}
}

func read(t *testing.T, f string) string {
	t.Helper()
	b, err := os.ReadFile(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// install runs the hardened container on localhost and saves the connection; the keys go through a 0600 file only.
// Again without keys: the container is replaced, the keys and the port stay.
func TestServerInstall(t *testing.T) {
	dir, l := fakeRuntime(t)
	ctx := context.Background()
	t.Setenv("OPENAI_API_KEY", "sk-secret-1234")
	t.Setenv("OPENAI_BASE_URL", "https://gw.example.com/v1")
	t.Setenv("GITHUB_TOKEN", "not-a-model-key")
	l.Env = localEnv()
	if _, err := (target{URL: "https://team.example.com", Token: "x"}).save(); err != nil {
		t.Fatal(err)
	}
	var steps []string
	step := func(s string) { steps = append(steps, s) }
	s, err := l.install(ctx, step)
	if err != nil || s != (target{localURL(l.Port), "tok"}) || saved() != s {
		t.Fatalf("%+v saved %+v: %v", s, saved(), err)
	}
	if all := strings.Join(steps, "\n"); !strings.Contains(all, "https://team.example.com") || strings.Contains(all, "sk-secret") {
		t.Fatalf("steps:\n%s", all)
	}
	argv := read(t, filepath.Join(dir, "argv"))
	for _, want := range []string{
		"--cap-drop ALL --cap-add CHOWN", "no-new-privileges", "--init", "--restart unless-stopped", "--memory 3g", "--cpus 2", "--pids-limit 4096",
		"-p 127.0.0.1:" + strconv.Itoa(l.Port) + ":3000", "-v diffharbor-local-data:/data", "-v diffharbor-local-cache:/cache", "--label dev.diffharbor.local=1",
		"ghcr.io/marcomaiermm/diffharbor:latest",
	} {
		if !strings.Contains(argv, want) {
			t.Errorf("argv lacks %q:\n%s", want, argv)
		}
	}
	f, _ := keysFile()
	if fi, err := os.Stat(f); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("keys file: %v %v", fi, err)
	}

	for k := range localEnv() {
		t.Setenv(k, "")
	}
	l.Env, l.Port = localEnv(), 0
	if s2, err := l.install(ctx, step); err != nil || s2 != s {
		t.Fatalf("again: %+v %v", s2, err)
	}
	if env := read(t, filepath.Join(dir, "envfile")); !strings.Contains(env, "OPENAI_API_KEY=sk-secret-1234\nOPENAI_BASE_URL=https://gw.example.com/v1\n") || strings.Contains(env, "not-a-model-key") {
		t.Fatalf("the second container's env:\n%s", env)
	}
	if _, err := os.Stat(filepath.Join(dir, "c-"+localOld)); err == nil {
		t.Fatal("the old container is still there")
	}
	if argv = read(t, filepath.Join(dir, "argv")); strings.Contains(argv, "sk-secret") {
		t.Fatalf("a key in argv:\n%s", argv)
	}
}

// A new container that crashes goes, the one from before comes back; the error has the log without the key.
func TestServerInstallRollsBack(t *testing.T) {
	dir, l := fakeRuntime(t)
	ctx, step := context.Background(), func(string) {}
	if _, err := l.install(ctx, step); err != nil {
		t.Fatal(err)
	}
	before := saved()
	f, _ := keysFile()
	keys := read(t, f)
	if err := os.WriteFile(filepath.Join(dir, "crash"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	defer func(d time.Duration) { healthWait = d }(healthWait)
	healthWait = time.Second
	l.Env, l.Port = map[string]string{"OPENAI_API_KEY": "sk-secret-1234"}, 1 // nothing answers there
	_, err := l.install(ctx, step)
	if err == nil || !strings.Contains(err.Error(), "crashed") || !strings.Contains(err.Error(), "fatal: bad key ***") || !strings.Contains(err.Error(), "from before runs again") {
		t.Fatalf("%v", err)
	}
	if c, err := l.find(ctx, localName); err != nil || c == nil || !c.State.Running || saved() != before {
		t.Fatalf("after the rollback: %+v %v", c, err)
	}
	if got := read(t, f); got != keys {
		t.Fatalf("the keys of the failed install stayed: %q", got)
	}
	if !strings.HasSuffix(read(t, filepath.Join(dir, "argv")), "start diffharbor-local\ncontainer inspect diffharbor-local\n") {
		t.Fatal("the old container wasn't started")
	}
}

// A container of that name that install didn't make is left alone by every command.
func TestServerForeignContainer(t *testing.T) {
	dir, l := fakeRuntime(t)
	ctx := context.Background()
	foreign := `[{"State":{"Running":true},"Config":{"Labels":{}}}]`
	if err := os.WriteFile(filepath.Join(dir, "c-"+localName), []byte(foreign), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := l.install(ctx, func(string) {}); err == nil || !strings.Contains(err.Error(), localLabel) {
		t.Fatalf("install: %v", err)
	}
	if err := uninstall(ctx, true); err == nil || !strings.Contains(err.Error(), localLabel) {
		t.Fatalf("uninstall: %v", err)
	}
	if read(t, filepath.Join(dir, "c-"+localName)) != foreign {
		t.Fatal("the foreign container changed")
	}
	for _, line := range strings.Split(strings.TrimSpace(read(t, filepath.Join(dir, "argv"))), "\n") {
		if !strings.HasPrefix(line, "ps ") && !strings.HasPrefix(line, "container inspect ") {
			t.Errorf("ran %q", line)
		}
	}
}

// uninstall keeps the volumes and the keys, --purge deletes them, also when the container is gone already.
func TestServerUninstall(t *testing.T) {
	dir, l := fakeRuntime(t)
	ctx := context.Background()
	l.Env = map[string]string{"OPENAI_API_KEY": "sk-secret-1234"}
	if _, err := l.install(ctx, func(string) {}); err != nil {
		t.Fatal(err)
	}
	vol := filepath.Join(dir, "v-"+localData)
	keys, _ := keysFile()
	if err := uninstall(ctx, false); err != nil {
		t.Fatal(err)
	}
	if saved() != (target{}) {
		t.Fatal("the connection to the removed server is still saved")
	}
	for _, f := range []string{vol, keys} {
		if _, err := os.Stat(f); err != nil {
			t.Fatal(err)
		}
	}
	if err := uninstall(ctx, true); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{vol, keys} {
		if _, err := os.Stat(f); err == nil {
			t.Fatal(f, "is still there")
		}
	}
	if err := os.WriteFile(vol, nil, 0o600); err != nil { // someone else's: no label
		t.Fatal(err)
	}
	if _, err := l.install(ctx, func(string) {}); err == nil || !strings.Contains(err.Error(), "didn't make it") {
		t.Fatalf("installed over somebody else's volume: %v", err)
	}
	if err := uninstall(ctx, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(vol); err != nil {
		t.Fatal("a volume that isn't ours was deleted")
	}
	if err := os.WriteFile(filepath.Join(dir, "busy"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := uninstall(ctx, true); err == nil {
		t.Fatal("no error for a volume that can't be inspected")
	}
	if _, err := os.Stat(vol); err != nil {
		t.Fatal("a volume was deleted without knowing whose it is")
	}
}

// A connection that can't be saved leaves the server from before, and one picked provider keeps the others out.
func TestServerInstallNotSaved(t *testing.T) {
	dir, l := fakeRuntime(t)
	ctx, step := context.Background(), func(string) {}
	if _, err := l.install(ctx, step); err != nil {
		t.Fatal(err)
	}
	f, _ := serverFile()
	if err := os.Remove(f); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(f, "x"), 0o700); err != nil { // no file can take its place
		t.Fatal(err)
	}
	if _, err := l.install(ctx, step); err == nil || !strings.Contains(err.Error(), "from before runs again") {
		t.Fatal(err)
	}
	if !strings.Contains(read(t, filepath.Join(dir, "argv")), "start diffharbor-local\n") {
		t.Fatal("the old container wasn't started")
	}
}

func TestPicked(t *testing.T) {
	env := map[string]string{"ANTHROPIC_API_KEY": "k"}
	if got := picked(env, providers(env)...); !strings.HasPrefix(got["REVIEW_MODEL"], "anthropic/") || !strings.HasPrefix(got["VERIFY_MODEL"], "anthropic/") ||
		!strings.HasPrefix(got["FALLBACK_MODEL"], "anthropic/") || !strings.HasPrefix(got["FALLBACK_VERIFY_MODEL"], "anthropic/") || got["ANTHROPIC_API_KEY"] != "k" {
		t.Fatal(got)
	}
	env["DEEPSEEK_API_KEY"] = "k"
	if got := picked(env, providers(env)...); !strings.HasPrefix(got["REVIEW_MODEL"], "anthropic/") || !strings.HasPrefix(got["FALLBACK_MODEL"], "deepseek/") {
		t.Fatal(got)
	}
}

func TestModelAccess(t *testing.T) {
	dir, l := fakeRuntime(t)
	ctx := context.Background()
	if _, err := l.install(ctx, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if l.modelAccess(ctx) {
		t.Fatal("access without key and login")
	}
	if err := os.WriteFile(filepath.Join(dir, "loggedin"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if !l.modelAccess(ctx) {
		t.Fatal("the ChatGPT login doesn't count")
	}
	for env, want := range map[string]bool{
		"OPENAI_API_KEY=k": true, "OPENAI_API_KEY=": false, "AWS_REGION=eu-central-1": false,
		"AWS_REGION=eu-central-1 AWS_BEARER_TOKEN_BEDROCK=k": true, "AZURE_OPENAI_API_KEY=k": false,
	} {
		if got := keyed(parseEnv(strings.Fields(env))); got != want {
			t.Errorf("%s: %v", env, got)
		}
	}
}

func TestPlatformFlag(t *testing.T) {
	if got := strings.Join(runArgs("img", 3000, "f", "arm64"), " "); !strings.HasSuffix(got, "--platform linux/amd64 img") {
		t.Fatal(got)
	}
}

func TestPickPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	busy := ln.Addr().(*net.TCPAddr).Port //nolint:forcetypeassert // a TCP listener's
	quiet := func(string) {}
	if portFree(busy) {
		t.Error("a busy port is free")
	}
	if p, err := (localServer{}).pickPort(nil, quiet); err != nil || p < 3000 || p > 3099 {
		t.Error(p, err)
	}
	var c container
	c.HostConfig.PortBindings = map[string][]struct{ HostPort string }{"3000/tcp": {{HostPort: strconv.Itoa(busy)}}}
	if p, err := (localServer{}).pickPort(&c, quiet); err != nil || p != busy { // its own server holds it
		t.Error(p, err)
	}
}

// An old container that can't be removed doesn't undo the install: the new one stays, also in the next install, which
// removes the old one.
func TestServerInstallOldStays(t *testing.T) {
	dir, l := fakeRuntime(t)
	ctx, step := context.Background(), func(string) {}
	if _, err := l.install(ctx, step); err != nil {
		t.Fatal(err)
	}
	stuck := filepath.Join(dir, "stuck")
	if err := os.WriteFile(stuck, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	conn, _ := serverFile()
	if err := os.Remove(conn); err != nil {
		t.Fatal(err)
	}
	if s, err := l.install(ctx, step); err != nil || saved() != s {
		t.Fatalf("%v, saved %+v", err, saved())
	}
	if err := os.Remove(stuck); err != nil {
		t.Fatal(err)
	}
	before := len(read(t, filepath.Join(dir, "argv")))
	c, err := l.current(ctx, step)
	if err != nil || c == nil || strings.Contains(read(t, filepath.Join(dir, "argv"))[before:], "rename") {
		t.Fatalf("%+v %v", c, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "c-"+localOld)); err == nil {
		t.Fatal("the old container is still there")
	}
}

func TestMissing(t *testing.T) {
	for s, want := range map[string]bool{
		"Error: No such container: x": true, `Error: no such container "x"`: true, "Error: get x: no such volume": true,
		"dial unix /run/docker.sock: connect: no such file or directory": false,
	} {
		if missing(errors.New(s)) != want {
			t.Errorf("%q: %v", s, !want)
		}
	}
}

// Without a runtime --purge still deletes the keys, and says that the rest wasn't looked at.
func TestServerPurgeNoRuntime(t *testing.T) {
	fakeRuntime(t)
	f, _, err := storeKeys(map[string]string{"OPENAI_API_KEY": "sk-secret-1234"})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	if err := uninstall(context.Background(), true); err == nil || !strings.Contains(err.Error(), "Docker or Podman") {
		t.Fatal(err)
	}
	if _, err := os.Stat(f); err == nil {
		t.Fatal("the keys are still there")
	}
}

// An image the user names may have moved, so it is pulled again; one that can't be is used as it is here.
func TestServerPull(t *testing.T) {
	dir, l := fakeRuntime(t)
	t.Setenv("DIFFHARBOR_IMAGE", "example.com/dh:edge")
	for _, f := range []string{"here", "offline"} {
		if err := os.WriteFile(filepath.Join(dir, f), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := l.pull(context.Background(), "example.com/dh:edge", func(string) {}); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
	if argv := read(t, filepath.Join(dir, "argv")); strings.Count(argv, "pull ") != 2 {
		t.Fatalf("not pulled:\n%s", argv)
	}
}

// A runtime that is installed but doesn't answer may hold the server: neither status nor uninstall says there is none.
func TestServerSilentRuntime(t *testing.T) {
	fakeRuntime(t)
	bin := os.Getenv("PATH")
	_ = os.Remove(filepath.Join(bin, "podman"))
	if err := os.WriteFile(filepath.Join(bin, "podman"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{"status": statusCmd(context.Background()), "uninstall": uninstall(context.Background(), false)} {
		if err == nil || !strings.Contains(err.Error(), "podman doesn't answer") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
