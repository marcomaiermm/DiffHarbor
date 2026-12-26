package main

import (
	"context"
	"diffharbor/internal/agent"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"

	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
)

// initCmd is the guided setup: a server, a model for one on this machine, the coding agents' skill. Each part is a
// command of its own too, for scripts.
func initCmd(args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("%w: diffharbor init", errUsage)
	}
	if !isTerminal(os.Stdin) || !isTerminal(os.Stderr) {
		return fmt.Errorf("%w: init asks questions and needs a terminal; without one: diffharbor server install or connect, then diffharbor skill install", errUsage)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	say("\n%s\n", title("setup"))
	err := setupServer(ctx)
	if err == nil {
		err = setupSkill(ctx)
	}
	if errors.Is(err, huh.ErrUserAborted) || ctx.Err() != nil {
		say("\n%s", dim.Render("Stopped. Run diffharbor init again to go on."))
		return errInterrupted
	}
	if err != nil {
		return err
	}
	say("\n%s In a repo with changes, run %s\n", good.Bold(true).Render("Ready."), accent.Render("diffharbor review"))
	return nil
}

// say prints to stderr, where the questions are.
func say(format string, args ...any) {
	_, _ = lipgloss.Fprintln(os.Stderr, fmt.Sprintf(format, args...))
}

// answered keeps an answer on the screen: a form clears itself.
func answered(what, value string) {
	say("  %s %s %s", good.Render("✓"), dim.Render(fmt.Sprintf("%-7s", what)), value)
}

// ask shows fields as one form.
func ask(ctx context.Context, fields ...huh.Field) error {
	keys := huh.NewDefaultKeyMap()
	keys.Select.Filter.SetEnabled(false) // a few options, nothing to search
	keys.MultiSelect.Filter.SetEnabled(false)
	keys.MultiSelect.Toggle.SetHelp("space", "on/off")
	keys.MultiSelect.Submit.SetHelp("enter", "continue")
	return huh.NewForm(huh.NewGroup(fields...)).WithKeyMap(keys).WithTheme(huh.ThemeFunc(theme)).WithOutput(os.Stderr).RunWithContext(ctx)
}

// theme is huh's 16-color one in the CLI's accent.
func theme(dark bool) *huh.Styles {
	t := huh.ThemeBase16(dark)
	f := &t.Focused
	f.Base = f.Base.BorderForeground(lipgloss.Cyan)
	f.Title = f.Title.Foreground(lipgloss.Cyan).Bold(true)
	f.Description = lipgloss.NewStyle() // the theme's gray is unreadable on many dark backgrounds
	f.SelectSelector = accent.SetString("› ")
	f.MultiSelectSelector = accent.SetString("› ")
	f.SelectedPrefix = good.SetString("[x] ")
	f.UnselectedPrefix = dim.SetString("[ ] ")
	return t
}

func setupServer(ctx context.Context) error {
	now, _ := connected() // none yet, or a broken file: both ask
	var opts []huh.Option[string]
	if now.URL != "" && now.check(ctx) == nil {
		opts = append(opts, huh.NewOption("Keep "+now.URL, "keep"))
	}
	opts = append(opts, huh.NewOption("On this machine, in a container", "local"), huh.NewOption("A server that runs already", "remote"))
	var where string
	if err := ask(ctx, huh.NewSelect[string]().Title("Where do reviews run?").Options(opts...).Value(&where)); err != nil {
		return err
	}
	switch where {
	case "local":
		return setupLocal(ctx)
	case "remote":
		return setupRemote(ctx)
	}
	answered("Server", now.URL)
	return nil
}

func setupRemote(ctx context.Context) error {
	var s target
	for { // until they work: what was entered stays, a typo is in one of them
		err := ask(ctx,
			huh.NewInput().Title("Server URL").Placeholder("https://diffharbor.example.com").Value(&s.URL).Validate(func(v string) error {
				_, err := serverURL(v)
				return err
			}),
			huh.NewInput().Title("Token").Description("On the server: docker compose exec -T diffharbor cat /data/cli-token").
				EchoMode(huh.EchoModePassword).Value(&s.Token).Validate(notBlank))
		if err != nil {
			return err
		}
		if s.URL, err = serverURL(s.URL); err != nil {
			return err
		}
		s.Token = strings.TrimSpace(s.Token)
		s.warnPlain()
		if err = s.check(ctx); err == nil {
			break
		}
		say("  %s %v\n", bad.Render("✗"), err)
	}
	if _, err := s.save(); err != nil {
		return err
	}
	answered("Server", s.URL)
	return nil
}

func notBlank(v string) error {
	if strings.TrimSpace(v) == "" {
		return errors.New("it is empty")
	}
	return nil
}

// modelKeys are the providers init asks a key for; the env takes the others, see the docs.
var modelKeys = []struct{ name, env string }{
	{"Anthropic", "ANTHROPIC_API_KEY"}, {"OpenAI", "OPENAI_API_KEY"}, {"DeepSeek", "DEEPSEEK_API_KEY"},
}

func setupLocal(ctx context.Context) error {
	runtime, err := findRuntime(ctx)
	if err != nil {
		return err
	}
	l := localServer{Runtime: runtime}
	model, err := askModel(ctx, &l)
	if err != nil {
		return err
	}
	var s target
	err = live(ctx, "", func() (err error) {
		s, err = l.install(ctx, func(m string) { log.Print(m) })
		return err
	})
	if err != nil {
		return err
	}
	if model == "login" {
		say("\n  %s", dim.Render("The login runs in Pi: /login, OpenAI (ChatGPT Plus/Pro), Device code login, then /quit."))
		c := loginCommand(runtime)
		c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := c.Run(); err != nil {
			return fmt.Errorf("the ChatGPT login: %w; run diffharbor init again", err)
		}
	}
	answered("Server", s.URL)
	if !l.modelAccess(ctx) {
		say("  %s No model yet: reviews fail until you run diffharbor init again and pick one.", bad.Render("!"))
	}
	if h := l.bootHint(ctx); h != "" {
		say("  %s %s", dim.Render("i"), h)
	}
	return nil
}

// askModel asks how the server gets at a model: "keep", "env", "login", "later", or a key's name. What the server is
// to store goes into l.Env.
func askModel(ctx context.Context, l *localServer) (string, error) {
	var opts []huh.Option[string]
	_, stored, err := storedKeys()
	if err != nil {
		return "", err
	}
	if keyed(stored) || l.modelAccess(ctx) {
		opts = append(opts, huh.NewOption("Keep the one that is set up", "keep"))
	}
	env := localEnv()
	if keyed(env) {
		opts = append(opts, huh.NewOption("The keys in your environment: "+strings.Join(slices.Sorted(maps.Keys(env)), ", "), "env"))
	}
	opts = append(opts, huh.NewOption("ChatGPT subscription, log in", "login"))
	for _, k := range modelKeys {
		opts = append(opts, huh.NewOption(k.name+" API key", k.env))
	}
	opts = append(opts, huh.NewOption("Later", "later"))
	var model string
	err = ask(ctx, huh.NewSelect[string]().Title("Which model reviews?").Description("Your code goes to its provider.").Options(opts...).Value(&model))
	if err != nil {
		return "", err
	}
	switch model {
	case "env":
		l.Env = picked(env, providers(env)...)
	case "login":
		l.Env = picked(nil, agent.Matrix[0])
	}
	if strings.HasSuffix(model, "_API_KEY") {
		var key string
		err = ask(ctx, huh.NewInput().Title(model).Description("Kept in a file only you can read.").EchoMode(huh.EchoModePassword).
			Value(&key).Validate(notBlank))
		if err != nil {
			return "", err
		}
		env := map[string]string{model: strings.TrimSpace(key)}
		l.Env = picked(env, providers(env)...)
	}
	return model, err
}

// picked is env and the models of its providers ps, for the review and its fallback, the verify passes too, which a
// review.json could name else: the keys stored before and a login stay, but the code goes only where the person said.
func picked(env map[string]string, ps ...agent.Provider) map[string]string {
	first, next := ps[0], ps[min(1, len(ps)-1)]
	out := map[string]string{
		"REVIEW_MODEL": first.Review, "VERIFY_MODEL": first.Verify,
		"FALLBACK_MODEL": next.Review, "FALLBACK_VERIFY_MODEL": next.Verify,
	}
	maps.Copy(out, env)
	return out
}

func setupSkill(ctx context.Context) error {
	ts, err := skillTargets()
	if err != nil {
		return err
	}
	var opts []huh.Option[int]
	for i, t := range ts {
		name := strings.Join(t.Agents, ", ")
		switch t.state() {
		case "current":
			answered("Skill", name)
		case "foreign":
			say("  %s %s has another skill named diffharbor, left alone", bad.Render("!"), t.Dir)
		case "unreadable":
			say("  %s %s can't be read, left alone", bad.Render("!"), t.file())
		default:
			opts = append(opts, huh.NewOption(name, i).Selected(true))
		}
	}
	if len(opts) == 0 {
		return nil
	}
	var picked []int
	err = ask(ctx, huh.NewMultiSelect[int]().Title("Install the DiffHarbor skill for your coding agents?").
		Description("They can then review their own changes and fix the findings.").Options(opts...).Height(len(opts)+2).Value(&picked)) // title and description; huh's own height hides the options
	if err != nil {
		return err
	}
	for _, i := range picked {
		if _, err := ts[i].install(false); err != nil {
			return err
		}
		answered("Skill", strings.Join(ts[i].Agents, ", "))
	}
	return nil
}

// serverURL is v as connect takes it: http(s) with a host, no slash at the end.
func serverURL(v string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(v))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("%q: want http(s)://host[:port]", v)
	}
	return strings.TrimSuffix(u.String(), "/"), nil
}
