package main

// `diffharbor server`: a DiffHarbor server in a container on this machine, for a CLI without a team server.

import (
	"bytes"
	"cmp"
	"context"
	"diffharbor/internal/agent"
	"diffharbor/internal/proc"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const serverUsage = `diffharbor server install [--port <port>] [--runtime docker|podman]
      run a server in a container on this machine and connect to it; again: upgrade it, take new model keys
diffharbor server status     is it running, its version, has it a model key or login
diffharbor server logs [-f]
diffharbor server uninstall [--purge]
      remove the container; --purge also its data, cache and stored model keys

install takes the model keys set in your environment (OPENAI_API_KEY, ANTHROPIC_API_KEY, ...) and keeps them in
diffharbor/server.env in your config dir. DIFFHARBOR_IMAGE runs another image. The container gets no Docker: checks
that need it (testcontainers) can't run. The image is amd64, on arm64 it runs emulated.
`

// The names are not the compose file's, so both can be on one machine.
const (
	localName  = "diffharbor-local"
	localOld   = localName + "-old" // the container install replaces, until the new one is healthy
	localData  = localName + "-data"
	localCache = localName + "-cache"
	localLabel = "dev.diffharbor.local" // =1; a container without it is never touched
	// volumeLabel prints a volume's, "" without one.
	volumeLabel = `{{index .Labels "` + localLabel + `"}}`
)

// healthWait is how long a new server may take to answer, emulated on arm64 too.
var healthWait = 2 * time.Minute

// localServer is the server on this machine.
type localServer struct {
	Runtime string            // docker or podman: findRuntime's, or the user's pick
	Port    int               // on 127.0.0.1; 0 = the installed server's, else a free one
	Env     map[string]string // model keys to store (localEnv), over the stored ones; may be nil
}

// container is what the server's container says about itself.
type container struct {
	State        struct{ Running bool }
	RestartCount int
	Config       struct {
		Image  string
		Env    []string
		Labels map[string]string
	}
	HostConfig struct {
		PortBindings map[string][]struct{ HostPort string }
	}
}

func (c container) port() int {
	for _, b := range c.HostConfig.PortBindings["3000/tcp"] {
		if p, err := strconv.Atoi(b.HostPort); err == nil {
			return p
		}
	}
	return 0
}

func localURL(port int) string { return fmt.Sprintf("http://127.0.0.1:%d", port) }

// run runs the container runtime and returns its stdout; an error carries its stderr only, as inspect's stdout has the keys.
func (l localServer) run(ctx context.Context, args ...string) (string, error) {
	c := exec.CommandContext(ctx, l.Runtime, args...)
	c.WaitDelay = 5 * time.Second
	var out, stderr bytes.Buffer
	c.Stdout, c.Stderr = &out, &stderr
	if err := c.Run(); err != nil {
		return "", fmt.Errorf("%s %s: %w: %s", l.Runtime, args[0], err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

// missing reports the runtime's answer that there is none. Not any "no such": a socket that is gone is "no such file".
func missing(err error) bool {
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "no such container") || strings.Contains(s, "no such volume")
}

// find is our container of that name, nil without one. One that isn't ours is an error.
func (l localServer) find(ctx context.Context, name string) (*container, error) {
	out, err := l.run(ctx, "container", "inspect", name)
	if err != nil {
		if missing(err) {
			return nil, nil //nolint:nilnil // none is an answer
		}
		return nil, err
	}
	var cs []container
	if err := json.Unmarshal([]byte(out), &cs); err != nil || len(cs) != 1 {
		return nil, fmt.Errorf("%s container inspect %s: unexpected answer", l.Runtime, name)
	}
	if cs[0].Config.Labels[localLabel] != "1" {
		return nil, fmt.Errorf("the %s container %s isn't from `diffharbor server install` (no label %s=1): rename or remove it yourself", l.Runtime, name, localLabel)
	}
	return &cs[0], nil
}

// usable reports why the runtime can't run containers: ps needs the daemon, or podman's machine.
func (l localServer) usable(ctx context.Context) error {
	if _, err := exec.LookPath(l.Runtime); err != nil {
		return fmt.Errorf("%s isn't installed", l.Runtime)
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if _, err := l.run(ctx, "ps", "-q"); err != nil {
		return fmt.Errorf("%s doesn't answer, start it or check your access to it: %w", l.Runtime, err)
	}
	return nil
}

// runtimes are the usable ones, docker first. silent are those installed that don't answer: a server may be there.
func runtimes(ctx context.Context) (ok, silent []string, err error) {
	var errs []error
	for _, rt := range []string{"docker", "podman"} {
		if err := (localServer{Runtime: rt}).usable(ctx); err != nil {
			errs = append(errs, err)
			if _, err := exec.LookPath(rt); err == nil {
				silent = append(silent, rt)
			}
			continue
		}
		ok = append(ok, rt)
	}
	if ok == nil {
		return nil, silent, fmt.Errorf("the local server needs a running Docker or Podman:\n%w", errors.Join(errs...))
	}
	return ok, silent, nil
}

// findRuntime is the runtime that has the local server, else docker, else podman.
func findRuntime(ctx context.Context) (string, error) {
	rts, _, err := runtimes(ctx)
	if err != nil {
		return "", err
	}
	for _, rt := range rts {
		for _, name := range []string{localName, localOld} {
			if c, err := (localServer{Runtime: rt}).find(ctx, name); err == nil && c != nil {
				return rt, nil
			}
		}
	}
	return rts[0], nil
}

// needs are the env vars that let p's passes authenticate: all of one set.
func needs(p agent.Provider) [][]string {
	if p.Need == nil {
		return [][]string{{agent.KeyEnv(p.Name)}}
	}
	return p.Need
}

// localEnv is what this process's env has of the model keys and what goes with them, as compose.example.yml passes them.
func localEnv() map[string]string {
	env := map[string]string{}
	for _, p := range agent.Matrix {
		names := slices.Concat(append(needs(p), p.Opt)...)
		if p.Proxy {
			names = append(names, strings.ToUpper(p.Name)+"_BASE_URL")
		}
		for _, k := range names {
			if v := strings.TrimSpace(os.Getenv(k)); v != "" {
				env[k] = v
			}
		}
	}
	return env
}

// providers are those env has all for that they need, the preferred first.
func providers(env map[string]string) []agent.Provider {
	return slices.DeleteFunc(slices.Clone(agent.Matrix), func(p agent.Provider) bool {
		return !slices.ContainsFunc(needs(p), func(set []string) bool {
			return !slices.ContainsFunc(set, func(k string) bool { return env[k] == "" })
		})
	})
}

func keyed(env map[string]string) bool { return len(providers(env)) > 0 }

func parseEnv(lines []string) map[string]string {
	env := map[string]string{}
	for _, l := range lines {
		if k, v, ok := strings.Cut(l, "="); ok && !strings.HasPrefix(l, "#") {
			env[k] = v
		}
	}
	return env
}

// keysFile holds the server's model keys, in the runtimes' --env-file format.
func keysFile() (string, error) {
	f, err := serverFile()
	return filepath.Join(filepath.Dir(f), "server.env"), err
}

// storedKeys is keysFile and what it holds.
func storedKeys() (string, map[string]string, error) {
	f, err := keysFile()
	if err != nil {
		return "", nil, err
	}
	b, err := os.ReadFile(f) //nolint:gosec // the user's config
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", nil, err
	}
	return f, parseEnv(strings.Split(string(b), "\n")), nil
}

// storeKeys puts env over the stored keys and returns the file and all it now holds.
func storeKeys(env map[string]string) (string, map[string]string, error) {
	f, all, err := storedKeys()
	if err != nil {
		return "", nil, err
	}
	maps.Copy(all, env)
	var out strings.Builder
	out.WriteString("# The model keys of the local server; `diffharbor server install` hands them to it.\n")
	for _, k := range slices.Sorted(maps.Keys(all)) {
		if strings.ContainsAny(all[k], "\r\n") {
			return "", nil, fmt.Errorf("%s has a line break", k)
		}
		fmt.Fprintf(&out, "%s=%s\n", k, all[k])
	}
	return f, all, proc.WriteAtomic(f, []byte(out.String())) // 0600
}

// localImage is the image of the CLI's version: client and server speak the same API.
func localImage() string {
	tag := version
	if version == "dev" {
		tag = "latest"
	}
	return cmp.Or(os.Getenv("DIFFHARBOR_IMAGE"), "ghcr.io/marcomaiermm/diffharbor:"+tag)
}

// platformFlag is the flag for hosts the amd64-only image isn't built for.
func platformFlag(arch string) []string {
	if arch == "amd64" {
		return nil
	}
	return []string{"--platform", "linux/amd64"}
}

// runArgs is compose.example.yml's diffharbor service as a command line, on localhost only and without Docker.
func runArgs(image string, port int, envFile, arch string) []string {
	args := []string{
		"run", "-d", "--name", localName, "--label", localLabel + "=1", "--init", "--restart", "unless-stopped", "--stop-timeout", "30",
		"--memory", "3g", "--cpus", "2", "--pids-limit", "4096", "--security-opt", "no-new-privileges", "--cap-drop", "ALL",
	}
	for _, c := range []string{"CHOWN", "DAC_OVERRIDE", "FOWNER", "KILL", "SETGID", "SETUID"} {
		args = append(args, "--cap-add", c)
	}
	args = append(args, "-p", fmt.Sprintf("127.0.0.1:%d:3000", port), "-v", localData+":/data", "-v", localCache+":/cache", "--env-file", envFile)
	return append(append(args, platformFlag(arch)...), image)
}

// install runs the image of the CLI's version, waits until it is healthy and saves the connection. An installed
// server is replaced, its volumes and keys stay; it comes back, with its keys, when the new one doesn't get healthy.
func (l localServer) install(ctx context.Context, step func(string)) (_ target, err error) {
	if err := l.usable(ctx); err != nil {
		return target{}, err
	}
	cur, err := l.current(ctx, step)
	if err != nil {
		return target{}, err
	}
	if l.Port, err = l.pickPort(cur, step); err != nil {
		return target{}, err
	}
	image := localImage()
	if err := l.pull(ctx, image, step); err != nil {
		return target{}, err
	}
	envFile, err := keysFile()
	if err != nil {
		return target{}, err
	}
	old, none := os.ReadFile(envFile) //nolint:gosec // the user's config
	defer func() {
		if err != nil && none == nil { // else the next install takes a provider that never worked
			err = errors.Join(err, proc.WriteAtomic(envFile, old))
		}
	}()
	_, keys, err := storeKeys(l.Env)
	if err != nil {
		return target{}, err
	}
	if err := l.volumes(ctx, cur != nil); err != nil {
		return target{}, err
	}
	if cur != nil {
		step("Stopping the installed server")
		if _, err := l.run(ctx, "rename", localName, localOld); err != nil {
			return target{}, err
		}
	}
	before := saved().URL
	s, err := l.start(ctx, cur != nil, runArgs(image, l.Port, envFile, runtime.GOARCH), keys, step)
	if err == nil {
		_, err = s.save()
	}
	if err != nil {
		undo, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute) // after Ctrl-C too
		defer cancel()
		if e := l.restore(undo); e != nil {
			return target{}, fmt.Errorf("%w\nputting things back as they were failed too, run diffharbor server install again: %w", err, e)
		}
		if cur != nil {
			err = fmt.Errorf("%w\nthe server from before runs again", err)
		}
		return target{}, err
	}
	if cur != nil {
		if _, err := l.run(ctx, "rm", localOld); err != nil { // the new one works all the same; the next install tries again
			step(fmt.Sprintf("The old container %s is still there: %v", localOld, err))
		}
	}
	if before != "" && before != s.URL {
		step(fmt.Sprintf("Replaced the saved server %s with %s (back: diffharbor connect %s)", before, s.URL, before))
	}
	return s, nil
}

// volumes makes the server's volumes, with our label: remove deletes no others. One that is there without it is
// somebody else's, unless our container uses it already.
func (l localServer) volumes(ctx context.Context, used bool) error {
	for _, v := range []string{localData, localCache} {
		if label, err := l.run(ctx, "volume", "inspect", "--format", volumeLabel, v); err == nil {
			if label != "1" && !used {
				return fmt.Errorf("the %s volume %s is there already, and DiffHarbor didn't make it. If nothing needs it, delete it: %s volume rm %s", l.Runtime, v, l.Runtime, v)
			}
			continue
		} else if !missing(err) {
			return err
		}
		if _, err := l.run(ctx, "volume", "create", "--label", localLabel+"=1", v); err != nil {
			return err
		}
	}
	return nil
}

// pickPort is the port to publish: the picked one, else the installed server's, else the first free one from 3000 on,
// as dev servers like 3000 too. The connection is saved, so nobody has to remember it.
func (l localServer) pickPort(cur *container, step func(string)) (int, error) {
	if l.Port != 0 {
		return l.Port, nil // the runtime says when it is in use
	}
	if cur != nil {
		return cur.port(), nil
	}
	for p := 3000; p < 3100; p++ {
		if portFree(p) {
			if p != 3000 {
				step(fmt.Sprintf("Port 3000 is in use, taking %d", p))
			}
			return p, nil
		}
	}
	return 0, errors.New("no free port from 3000 to 3099: pick one with --port")
}

func portFree(p int) bool {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
	if err != nil {
		return false
	}
	return ln.Close() == nil
}

// current is the installed server's container, nil without one. localOld is there when an install was killed or could
// not remove it: it goes when the new one works, else it is put back first.
func (l localServer) current(ctx context.Context, step func(string)) (*container, error) {
	old, err := l.find(ctx, localOld)
	if err != nil {
		return nil, err
	}
	if old != nil {
		if c, err := l.find(ctx, localName); err == nil && c != nil && c.State.Running && l.answers(ctx, c.port()) == nil {
			_, err := l.run(ctx, "rm", "-f", localOld)
			return c, err
		}
		step("Putting back the server an interrupted install left")
		if err := l.restore(ctx); err != nil {
			return nil, err
		}
	}
	return l.find(ctx, localName)
}

// pull fetches image. A version stays what it is, so one that is here is enough; DIFFHARBOR_IMAGE and latest may have
// moved.
func (l localServer) pull(ctx context.Context, image string, step func(string)) error {
	if runtime.GOARCH != "amd64" {
		step("The image is amd64: on this machine it runs emulated, slower")
	}
	_, err := l.run(ctx, "image", "inspect", image)
	here, own := err == nil, os.Getenv("DIFFHARBOR_IMAGE") != ""
	if here && !own && version != "dev" {
		return nil
	}
	step("Pulling the image " + image + ", the first time takes a few minutes")
	_, err = l.run(ctx, append(append([]string{"pull"}, platformFlag(runtime.GOARCH)...), image)...)
	if err != nil && here && own { // built here, or offline
		step("The image can't be pulled: using the one that is here")
		return nil
	}
	return err
}

// start runs the new container, after stopping the renamed old one that holds the port and the data, and checks it.
func (l localServer) start(ctx context.Context, old bool, args []string, keys map[string]string, step func(string)) (target, error) {
	if old {
		if _, err := l.run(ctx, "stop", localOld); err != nil {
			return target{}, err
		}
	}
	step("Starting the server")
	if _, err := l.run(ctx, args...); err != nil {
		return target{}, err
	}
	step("Waiting for the server to answer")
	s := target{URL: localURL(l.Port)}
	if err := l.healthy(ctx, s); err != nil {
		return target{}, fmt.Errorf("%w\n%s", err, l.lastLogs(ctx, keys))
	}
	token, err := l.run(ctx, "exec", localName, "cat", "/data/cli-token")
	if err != nil {
		return target{}, err
	}
	s.Token = token
	return s, s.check(ctx)
}

// healthy waits for s to answer. A container that ended or was restarted crashed: no use waiting for it.
func (l localServer) healthy(ctx context.Context, s target) error {
	ctx, cancel := context.WithTimeout(ctx, healthWait)
	defer cancel()
	for {
		resp, err := s.do(ctx, http.MethodGet, "/healthz", nil)
		if err == nil {
			return resp.Body.Close()
		}
		c, ferr := l.find(ctx, localName)
		if ferr == nil && (c == nil || !c.State.Running || c.RestartCount > 0) {
			return errors.New("the new server crashed")
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the new server doesn't answer: %w", err)
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// lastLogs are the container's last lines, without the keys should one have got there.
func (l localServer) lastLogs(ctx context.Context, keys map[string]string) string {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, l.Runtime, "logs", "--tail", "15", localName).CombinedOutput()
	if err != nil {
		return "no logs: " + err.Error()
	}
	text := string(out)
	for _, v := range keys {
		if len(v) >= 8 { // not a region
			text = strings.ReplaceAll(text, v, "***")
		}
	}
	return "its last log lines:\n" + strings.TrimSpace(text)
}

// restore removes the new container and puts the old one, if any, back in its place.
func (l localServer) restore(ctx context.Context) error {
	c, err := l.find(ctx, localName)
	if err != nil {
		return err
	}
	if c != nil {
		if _, err := l.run(ctx, "rm", "-f", localName); err != nil {
			return err
		}
	}
	old, err := l.find(ctx, localOld)
	if err != nil || old == nil {
		return err
	}
	if _, err := l.run(ctx, "rename", localOld, localName); err != nil {
		return err
	}
	_, err = l.run(ctx, "start", localName)
	return err
}

// modelAccess reports whether the server has a provider's key or the ChatGPT login: agent.Available in the container.
// It doesn't try them.
func (l localServer) modelAccess(ctx context.Context) bool {
	c, err := l.find(ctx, localName)
	if err != nil || c == nil {
		return false
	}
	if keyed(parseEnv(c.Config.Env)) {
		return true
	}
	_, err = l.run(ctx, "exec", localName, "grep", "-q", `"openai"`, "/data/pi/auth.json") // the tokens stay in there
	return err == nil
}

// loginCommand is the interactive ChatGPT login in the server; the caller sets its stdio.
func loginCommand(runtime string) *exec.Cmd {
	return exec.Command(runtime, "exec", "-it", localName, "diffharbor", "login")
}

// bootHint says what is missing for the server to come back after a reboot, "" when nothing: rootless Podman has no
// daemon that starts its containers.
func (l localServer) bootHint(ctx context.Context) string {
	if runtime.GOOS != "linux" || os.Getuid() == 0 || !l.rootlessPodman(ctx) {
		return ""
	}
	ask := func(name string, args ...string) string {
		out, _ := exec.CommandContext(ctx, name, args...).Output() // is-enabled exits 1 for "disabled"
		return strings.TrimSpace(string(out))
	}
	if unit := ask("systemctl", "--user", "cat", "podman-restart.service"); strings.Contains(unit, "restart-policy=always") && !strings.Contains(unit, "unless-stopped") {
		return "After a reboot, start the server yourself (this Podman's podman-restart.service leaves it out): podman start " + localName
	}
	var cmds []string
	if ask("systemctl", "--user", "is-enabled", "podman-restart.service") != "enabled" {
		cmds = append(cmds, "systemctl --user enable podman-restart.service")
	}
	if ask("loginctl", "show-user", strconv.Itoa(os.Getuid()), "--property=Linger", "--value") != "yes" {
		cmds = append(cmds, "loginctl enable-linger")
	}
	if cmds == nil {
		return ""
	}
	return "Rootless Podman doesn't start the server after a reboot. To have it do so: " + strings.Join(cmds, " && ")
}

// rootlessPodman also sees one behind the docker CLI.
func (l localServer) rootlessPodman(ctx context.Context) bool {
	if l.Runtime == "podman" {
		return true
	}
	v, _ := l.run(ctx, "version", "--format", "{{range .Server.Components}}{{.Name}} {{end}}")
	i, _ := l.run(ctx, "info", "--format", "{{.SecurityOptions}}")
	return strings.Contains(v, "Podman") && strings.Contains(i, "rootless")
}

// saved is the server connect or install saved, without the env's; zero without one.
func saved() target {
	var s target
	if f, err := serverFile(); err == nil {
		if b, err := os.ReadFile(f); err == nil { //nolint:gosec // the user's config
			_ = json.Unmarshal(b, &s) // a broken file is replaced
		}
	}
	return s
}

func serverCmd(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("%w:\n%s", errUsage, strings.TrimSpace(serverUsage))
	}
	fs := flag.NewFlagSet("server "+args[0], flag.ContinueOnError)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	run := func(cmd func() error) error {
		if err := fs.Parse(args[1:]); err != nil {
			return usageErr(err)
		}
		if fs.NArg() > 0 {
			return fmt.Errorf("%w: server %s takes no arguments: %q", errUsage, args[0], fs.Args())
		}
		err := cmd()
		if err != nil && ctx.Err() != nil {
			return fmt.Errorf("%w: %w", errInterrupted, err)
		}
		return err
	}
	switch args[0] {
	case "install":
		l := localServer{Env: localEnv()}
		fs.IntVar(&l.Port, "port", 0, "the `port` on localhost (default the installed server's, else the first free one from 3000)")
		fs.StringVar(&l.Runtime, "runtime", "", "docker or podman (default the one that has the server, else docker, else podman)")
		return run(func() error { return installCmd(ctx, l) })
	case "status":
		return run(func() error { return statusCmd(ctx) })
	case "logs":
		follow := fs.Bool("f", false, "follow the log")
		return run(func() error { return logsCmd(ctx, *follow) })
	case "uninstall":
		purge := fs.Bool("purge", false, "also delete the server's data, cache and stored model keys")
		return run(func() error { return uninstall(ctx, *purge) })
	case "help", "--help", "-h":
		fmt.Print(serverUsage)
		return nil
	}
	return fmt.Errorf("%w: server %s: unknown command\n%s", errUsage, args[0], strings.TrimSpace(serverUsage))
}

func installCmd(ctx context.Context, l localServer) error {
	if l.Runtime != "" && l.Runtime != "docker" && l.Runtime != "podman" {
		return fmt.Errorf("%w: --runtime %q: want docker or podman", errUsage, l.Runtime)
	}
	if l.Port < 0 || l.Port > 65535 {
		return fmt.Errorf("%w: --port %d: want 1 to 65535", errUsage, l.Port)
	}
	if l.Runtime == "" {
		rt, err := findRuntime(ctx)
		if err != nil {
			return err
		}
		l.Runtime = rt
	}
	var s target
	err := live(ctx, title("server on this machine"), func() (err error) {
		s, err = l.install(ctx, func(m string) { log.Print(m) })
		return err
	})
	if err != nil {
		return err
	}
	fmt.Printf("The server runs on %s (%s container %s), diffharbor review uses it.\n", s.URL, l.Runtime, localName)
	if f, keys, err := storedKeys(); err == nil && len(keys) > 0 {
		fmt.Printf("Model settings in %s: %s\n", f, strings.Join(slices.Sorted(maps.Keys(keys)), ", "))
	}
	if !l.modelAccess(ctx) {
		fmt.Println(noModel(l.Runtime))
	}
	if h := l.bootHint(ctx); h != "" {
		fmt.Println(h)
	}
	return nil
}

func noModel(runtime string) string {
	return "It can't review yet, a model key or login is missing. Set OPENAI_API_KEY, ANTHROPIC_API_KEY or another provider's key and run\n" +
		"`diffharbor server install` again, or log in with ChatGPT: " + strings.Join(loginCommand(runtime).Args, " ")
}

// installed is the local server and its container.
func installed(ctx context.Context) (localServer, *container, error) {
	rt, err := findRuntime(ctx)
	if err != nil {
		return localServer{}, nil, err
	}
	l := localServer{Runtime: rt}
	c, err := l.find(ctx, localName)
	if err == nil && c == nil {
		if _, silent, _ := runtimes(ctx); len(silent) > 0 {
			return l, nil, fmt.Errorf("no local server in %s, and %s doesn't answer: start it if the server is there", rt, silent[0])
		}
		err = errors.New("no local server: diffharbor server install")
	}
	return l, c, err
}

func statusCmd(ctx context.Context) error {
	l, c, err := installed(ctx)
	if err != nil {
		return err
	}
	if !c.State.Running {
		fmt.Printf("stopped    %s start %s\nurl        %s\nimage      %s\n", l.Runtime, localName, localURL(c.port()), c.Config.Image)
		return nil
	}
	state := "running"
	if err := l.answers(ctx, c.port()); err != nil {
		state = "running, but doesn't answer: diffharbor server logs"
	}
	v, err := l.run(ctx, "exec", localName, "diffharbor", "version")
	if err != nil {
		v = "unknown"
	}
	if v != version {
		v += ", the CLI is " + version
		if version != "dev" {
			v += ": diffharbor update, then diffharbor server install"
		}
	}
	model := "key or login present"
	if !l.modelAccess(ctx) {
		model = "missing\n" + noModel(l.Runtime)
	}
	fmt.Printf("%s (%s)\nurl        %s\nimage      %s\nversion    %s\nmodel      %s\n", state, l.Runtime, localURL(c.port()), c.Config.Image, v, model)
	return nil
}

func (l localServer) answers(ctx context.Context, port int) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	resp, err := target{URL: localURL(port)}.do(ctx, http.MethodGet, "/healthz", nil)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

func logsCmd(ctx context.Context, follow bool) error {
	l, _, err := installed(ctx)
	if err != nil {
		return err
	}
	args := []string{"logs"}
	if follow {
		args = append(args, "-f")
	}
	c := exec.CommandContext(ctx, l.Runtime, append(args, localName)...)
	c.Stdout, c.Stderr = os.Stdout, os.Stderr
	if err := c.Run(); err != nil && ctx.Err() == nil { // Ctrl-C is how -f ends
		return err
	}
	return nil
}

// uninstall removes the server from every runtime here, and the saved connection to it. Its volumes and the keys only with purge.
func uninstall(ctx context.Context, purge bool) error {
	f, err := keysFile()
	if err != nil {
		return err
	}
	rts, silent, none := runtimes(ctx) // none: the keys go all the same, they are the user's secrets
	found := false
	var kept []string
	for _, rt := range rts {
		l := localServer{Runtime: rt}
		removed, err := l.remove(ctx, purge)
		if err != nil {
			return err
		}
		found = found || removed
		for _, v := range []string{localData, localCache} {
			if _, err := l.run(ctx, "volume", "inspect", v); err == nil && !purge {
				kept = append(kept, "the "+rt+" volume "+v)
			}
		}
	}
	if purge {
		if err := os.Remove(f); err == nil {
			fmt.Println("Deleted the stored model keys.")
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	} else if proc.Exists(f) {
		kept = append(kept, "the model keys in "+f)
	}
	if none != nil {
		return none
	}
	if len(kept) > 0 {
		fmt.Printf("Kept: %s. diffharbor server uninstall --purge deletes that.\n", strings.Join(kept, ", "))
	}
	if len(silent) > 0 {
		return fmt.Errorf("%s doesn't answer: a server there stays, start it and uninstall again", silent[0])
	}
	if !found {
		fmt.Println("No local server is installed.")
	}
	return nil
}

// remove removes our containers, with purge the volumes with our label too, and reports whether there was a container.
func (l localServer) remove(ctx context.Context, purge bool) (found bool, err error) {
	for _, name := range []string{localName, localOld} {
		c, err := l.find(ctx, name)
		if err != nil {
			return found, err
		}
		if c == nil {
			continue
		}
		found = true
		if _, err := l.run(ctx, "stop", name); err != nil { // running reviews end cleanly
			return found, err
		}
		if _, err := l.run(ctx, "rm", name); err != nil {
			return found, err
		}
		fmt.Printf("Removed the %s container %s.\n", l.Runtime, name)
		if s := saved(); s.URL == localURL(c.port()) {
			f, err := serverFile()
			if err == nil {
				err = os.Remove(f)
			}
			if err != nil {
				return found, err
			}
			fmt.Println("Forgot the connection to " + s.URL + ".")
		}
	}
	if !purge {
		return found, nil
	}
	for _, v := range []string{localData, localCache} {
		label, err := l.run(ctx, "volume", "inspect", "--format", volumeLabel, v)
		if err != nil && missing(err) {
			continue
		}
		if err != nil { // whose it is stays unknown
			return found, err
		}
		if label != "1" {
			fmt.Printf("Left the %s volume %s: DiffHarbor didn't make it. To delete it: %s volume rm %s\n", l.Runtime, v, l.Runtime, v)
			continue
		}
		if _, err := l.run(ctx, "volume", "rm", v); err != nil { // no -f: Podman's removes containers with it
			return found, err
		}
		fmt.Printf("Deleted the %s volume %s.\n", l.Runtime, v)
	}
	return found, nil
}
