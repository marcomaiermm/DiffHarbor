package report

import (
	"cmp"
	"context"
	"diffharbor/internal/diff"
	"diffharbor/internal/proc"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Infra is Changes, Infrastructure: what the PR changes in its Terraform and OpenTofu modules, read from the files at
// the base and at the head (Static). A module is a directory. No plan and no provider schema are read, so whether a
// change replaces a resource stays unsaid.
type Infra struct {
	Resources []Resource
	Calls     map[string][]string // a changed module's directory -> the head's module blocks whose source is it, "path:line"
	Cut       bool                // a cap applied or a file went unread: the lists may be short
}

// Resource is a block of a module by its address in it: a resource (aws_sqs_queue.orders), a data source (data.…), a
// module call (module.net), a variable (var.region), a local (local.name), an output, a provider, the terraform block,
// or a .tfvars file's values (its file name). State "new", "changed", "removed", "moved" (Was: its address before the
// PR's moved block), or "" for one the PR leaves alone that a changed one names or that names a changed one.
type Resource struct {
	Dir, Addr  string
	State, Was string
	Path       string   // its file at the head, a removed one's on the base
	Line       int      // at the head; 0 for a removed one
	Attrs      []Attr   // a changed one's: what changed and what names another card; a new or removed one's first ones
	More       int      // its attributes left out
	Kept       bool     // removed with a removed block of destroy = false: out of the state, the object stays
	To         string   // removed, and a new moved block takes it there (into a module, to an instance): the object stays
	Notes      []string // what the PR's new import blocks, and its moved blocks that rename no block, say of it
	By         string   // "imported" or "moved" with such a block: the apply adopts or moves what exists, it creates nothing
	Risks      []string // fixed rules, see infraRisks
}

// Attr is an attribute; a nested block's stands under the block's name (ingress.from_port, a second ingress block's
// ingress[1].from_port). State "new", "changed" (Was: its value before), "dropped" or "". Refs: the addresses of its
// module its value names; Gone: the cards of those the head no longer declares.
type Attr struct {
	Name, Value, Was, State string
	Line                    int
	Path                    string // its file when it isn't the block's: terraform blocks add up over a module's files
	Refs, Gone              []string
}

const (
	maxInfraFiles = 300 // the files of the changed modules read, base and head together
	maxResources  = 60  // the cards: the changed ones, then what names them and what they name
	maxAttrs      = 10  // a new or removed card's rows
	maxAttrVal    = 140 // the bytes of a value the page shows
)

func tfFile(p string) bool {
	return strings.HasSuffix(p, ".tf") || strings.HasSuffix(p, ".tofu") || strings.HasSuffix(p, ".tfvars")
}

// hblock is a top-level block of an HCL file under its address; typ "moved", "removed" and "import" have none.
type hblock struct {
	typ, addr, path string
	line            int
	attrs           []hattr
}

// hattr is an attribute: val its expression with comments cut and white space folded, code what of it can name
// something (its strings' text left out, their ${…} kept), lit its heredocs as written: there the folded lines count.
type hattr struct {
	name, val, code, lit string
	line                 int
	path                 string // its file when it isn't its block's first: terraform blocks add up over a module's files
}

func (b hblock) attr(name string) string {
	for _, a := range b.attrs {
		if a.name == name {
			return a.val
		}
	}
	return ""
}

// hcl scans HCL by hand: blocks, attributes and where expressions end. It evaluates nothing.
// ponytail: no HCL library. It knows strings with ${…}, heredocs, comments and brackets; .tf.json, and what only
// evaluation tells (count, for_each, a dynamic block's instances), it doesn't read. hashicorp/hcl if that falls short.
type hcl struct {
	s       string
	i, line int
	code    *strings.Builder // an expression's code, while one is read
	nest    int              // the ${…} that are open
}

func (h *hcl) eol() {
	if n := strings.IndexByte(h.s[h.i:], '\n'); n >= 0 {
		h.i += n
	} else {
		h.i = len(h.s)
	}
}

// comment skips a comment at i and reports whether there was one.
func (h *hcl) comment() bool {
	rest := h.s[h.i:]
	switch {
	case rest[0] == '#' || strings.HasPrefix(rest, "//"):
		h.eol()
	case strings.HasPrefix(rest, "/*"):
		n := strings.Index(rest, "*/")
		if n < 0 {
			n = len(rest) - 2
		}
		h.line += strings.Count(rest[:n+2], "\n")
		h.i += n + 2
	default:
		return false
	}
	return true
}

// skip passes white space and comments, line ends too when nl.
func (h *hcl) skip(nl bool) {
	for h.i < len(h.s) {
		switch c := h.s[h.i]; {
		case c == '\n':
			if !nl {
				return
			}
			h.line++
			h.i++
		case c == ' ' || c == '\t' || c == '\r':
			h.i++
		case !h.comment():
			return
		}
	}
}

func (h *hcl) ident() string {
	j := h.i
	for j < len(h.s) && (h.s[j] == '_' || h.s[j] == '-' || h.s[j] >= '0' && h.s[j] <= '9' || h.s[j]|0x20 >= 'a' && h.s[j]|0x20 <= 'z') {
		j++
	}
	id := h.s[h.i:j]
	h.i = j
	return id
}

// str reads the quoted string at i and returns what it holds, as written; an unclosed one ends with its line.
func (h *hcl) str() string {
	h.i++
	start := h.i
	for h.i < len(h.s) {
		c := h.s[h.i]
		two := h.i+1 < len(h.s)
		switch {
		case c == '"':
			h.i++
			return h.s[start : h.i-1]
		case c == '\n':
			return h.s[start:h.i]
		case c == '\\', (c == '$' || c == '%') && two && h.s[h.i+1] == c: // \" and the escapes $${ and %%{
			h.i = min(h.i+2, len(h.s))
		case (c == '$' || c == '%') && two && h.s[h.i+1] == '{':
			h.i += 2
			h.interp()
		default:
			h.i++
		}
	}
	return h.s[start:]
}

// interp passes a ${…} from behind its opening brace: its text is code, its own strings included.
func (h *hcl) interp() {
	start := h.i
	h.nest++
	defer func() {
		if h.nest--; h.nest == 0 && h.code != nil {
			h.code.WriteString(" " + h.s[start:h.i] + " ")
		}
	}()
	for depth := 0; h.i < len(h.s); {
		switch h.s[h.i] {
		case '"':
			h.str()
			continue
		case '\n':
			h.line++
		case '{':
			depth++
		case '}':
			if depth == 0 {
				h.i++
				return
			}
			depth--
		}
		h.i++
	}
}

var (
	heredoc = regexp.MustCompile(`^<<-?([A-Za-z_][\w-]*)[ \t\r]*\n`)
	// an interpolation or a directive opens: ${…}, %{ if … }; $${ and %%{ are the text itself
	tmplOpen = regexp.MustCompile(`(?:^|[^$])\$\{|(?:^|[^%])%\{`)
)

// here reads the heredoc at i up to its closing line and returns its text, folded and as written.
func (h *hcl) here() (fold, lit string, ok bool) {
	m := heredoc.FindStringSubmatch(h.s[h.i:])
	if m == nil {
		return "", "", false
	}
	body := h.s[h.i+len(m[0]):]
	end, after := len(body), len(body)
	for off := 0; off < len(body); {
		l, rest, more := strings.Cut(body[off:], "\n")
		if strings.TrimSpace(l) == m[1] {
			end, after = off, off+len(l)
			break
		}
		if !more {
			break
		}
		off = len(body) - len(rest)
	}
	txt := body[:end]
	h.line += 1 + strings.Count(txt, "\n")
	h.i += len(m[0]) + after
	for rest := txt; h.code != nil; {
		at := tmplOpen.FindStringIndex(rest)
		if at == nil {
			break
		}
		sub := hcl{s: rest, i: at[1]}
		sub.interp()
		h.code.WriteString(" " + rest[at[1]:sub.i] + " ")
		rest = rest[sub.i:]
	}
	return strings.Join(strings.Fields(txt), " "), txt, true
}

// expr reads an expression to the end of its line outside every bracket, or to the brace that closes its block.
func (h *hcl) expr() (val, code, lit string) {
	var v, c, l strings.Builder
	h.code = &c
	defer func() { h.code = nil }()
	depth, gap := 0, false
	put := func(s string, isCode bool) {
		if gap && v.Len() > 0 {
			v.WriteByte(' ')
		}
		gap = false
		v.WriteString(s)
		if isCode {
			c.WriteString(s)
		} else {
			c.WriteByte(' ')
		}
	}
	for h.i < len(h.s) {
		switch ch := h.s[h.i]; {
		case ch == '\n':
			if depth == 0 {
				return v.String(), c.String(), l.String()
			}
			h.line++
			h.i++
			gap = true
			c.WriteByte(' ')
		case ch == ' ' || ch == '\t' || ch == '\r':
			h.i++
			gap = true
			c.WriteByte(' ')
		case h.comment():
			gap = true
		case ch == '"':
			start := h.i
			h.str()
			put(h.s[start:h.i], false)
		case ch == '<' && strings.HasPrefix(h.s[h.i:], "<<"):
			if txt, raw, ok := h.here(); ok {
				put(txt, false)
				l.WriteString(raw + "\x00")
			} else {
				put("<<", true)
				h.i += 2
			}
		case ch == '{' || ch == '[' || ch == '(':
			depth++
			put(string(ch), true)
			h.i++
		case ch == '}' || ch == ']' || ch == ')':
			if depth == 0 {
				return v.String(), c.String(), l.String()
			}
			depth--
			put(string(ch), true)
			h.i++
		default:
			j := h.i + 1
			for j < len(h.s) && !strings.ContainsRune(" \t\r\n#\"{}[]()/<", rune(h.s[j])) {
				j++
			}
			put(h.s[h.i:j], true)
			h.i = j
		}
	}
	return v.String(), c.String(), l.String()
}

// body reads a block's body up to its closing brace: its attributes into out under prefix, a nested block's under
// the block's type and labels. The file's own body (top set) hands each of its blocks to top.
func (h *hcl) body(prefix string, depth int, out *[]hattr, top func(typ string, labels []string, line int, attrs []hattr)) {
	var seen map[string]int
	for {
		h.skip(true)
		if h.i >= len(h.s) {
			return
		}
		if h.s[h.i] == '}' {
			h.i++
			if top == nil {
				return
			}
			continue
		}
		line := h.line
		name := h.ident()
		if name == "" { // not a body's line
			h.i++
			h.eol()
			continue
		}
		h.skip(false)
		if h.i < len(h.s) && h.s[h.i] == '=' && !strings.HasPrefix(h.s[h.i:], "==") {
			h.i++
			val, code, lit := h.expr()
			*out = append(*out, hattr{name: prefix + name, val: val, code: code, lit: lit, line: line})
			continue
		}
		var labels []string
		for h.i < len(h.s) && h.s[h.i] != '{' && h.s[h.i] != '\n' {
			if h.s[h.i] == '"' {
				labels = append(labels, h.str())
			} else if l := h.ident(); l != "" {
				labels = append(labels, l)
			} else {
				h.i++
			}
			h.skip(false)
		}
		if h.i >= len(h.s) || h.s[h.i] != '{' {
			continue
		}
		if depth > 32 { // deeper than any module: pass it as one expression
			h.expr()
			continue
		}
		h.i++
		if top != nil {
			var attrs []hattr
			h.body("", depth+1, &attrs, nil)
			top(name, labels, line, attrs)
			continue
		}
		key := strings.Join(append([]string{name}, labels...), ".")
		if seen == nil {
			seen = map[string]int{}
		}
		if seen[key]++; seen[key] > 1 { // ponytail: repeated blocks pair by position; one added in front reads as each one changed
			key += "[" + strconv.Itoa(seen[key]-1) + "]"
		}
		n := len(*out)
		h.body(prefix+key+".", depth+1, out, nil)
		if len(*out) == n {
			*out = append(*out, hattr{name: prefix + key, val: "{}", line: line})
		}
	}
}

// hclBlocks is the blocks of one file by address, a locals block as one per local; a .tfvars file is one block of its
// values under its name.
func hclBlocks(p, src string) []hblock {
	h := &hcl{s: strings.TrimPrefix(src, "\xef\xbb\xbf"), line: 1}
	var out []hblock
	var loose []hattr
	h.body("", 0, &loose, func(typ string, labels []string, line int, attrs []hattr) {
		b := hblock{typ: typ, path: p, line: line, attrs: attrs}
		switch n := len(labels); {
		case typ == "resource" && n == 2:
			b.addr = labels[0] + "." + labels[1]
		case typ == "data" && n == 2:
			b.addr = "data." + labels[0] + "." + labels[1]
		case typ == "module" && n == 1:
			b.addr = "module." + labels[0]
		case typ == "variable" && n == 1:
			b.addr = "var." + labels[0]
		case typ == "output" && n == 1:
			b.addr = "output." + labels[0]
		case typ == "provider" && n == 1:
			b.addr = "provider." + labels[0]
			if a := strings.Trim(b.attr("alias"), `"`); a != "" {
				b.addr += "." + a
			}
		case typ == "terraform" && n == 0:
			b.addr = "terraform"
		case typ == "locals" && n == 0:
			for _, a := range attrs {
				if !strings.Contains(a.name, ".") {
					out = append(out, hblock{typ: "local", addr: "local." + a.name, path: p, line: a.line, attrs: []hattr{{name: "value", val: a.val, code: a.code, lit: a.lit, line: a.line}}})
				}
			}
			return
		case (typ == "moved" || typ == "removed" || typ == "import") && n == 0:
		default: // check, what a later Terraform adds
			return
		}
		out = append(out, b)
	})
	if strings.HasSuffix(p, ".tfvars") && len(loose) > 0 {
		out = append(out, hblock{typ: "values", addr: path.Base(p), path: p, line: loose[0].line, attrs: loose})
	}
	return out
}

// tfmod is a module at one commit: its blocks by address, in file and line order.
type tfmod struct {
	blocks map[string]*hblock
	order  []string
	marks  []hblock        // its moved and import blocks
	kept   map[string]bool // what removed blocks with destroy = false take out of the state
}

func module(dir string, files []string, ref string, texts map[string]string) tfmod {
	m := tfmod{blocks: map[string]*hblock{}, kept: map[string]bool{}}
	for _, p := range files {
		if path.Dir(p) != dir {
			continue
		}
		for _, b := range hclBlocks(p, texts[ref+p]) {
			switch old := m.blocks[b.addr]; {
			case b.typ == "moved" || b.typ == "import":
				m.marks = append(m.marks, b)
			case b.typ == "removed":
				m.kept[b.attr("from")] = b.attr("lifecycle.destroy") == "false"
			case old != nil: // terraform blocks add up
				for _, a := range b.attrs {
					a.path = b.path
					old.attrs = append(old.attrs, a)
				}
			default:
				m.blocks[b.addr] = &b
				m.order = append(m.order, b.addr)
			}
		}
	}
	return m
}

var refTok = regexp.MustCompile(`[A-Za-z_][\w-]*(?:\.[A-Za-z_][\w-]*)+`)

// refs is the addresses code names that known knows: aws_sqs_queue.orders.arn names aws_sqs_queue.orders.
func refs(code, self string, known func(string) bool) []string {
	var out []string
	for _, t := range refTok.FindAllString(code, -1) {
		s := strings.SplitN(t, ".", 4)
		a := s[0] + "." + s[1]
		if s[0] == "data" && len(s) > 2 {
			a += "." + s[2]
		}
		if a != self && known(a) && !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	return out
}

// tfMarks is what the head's moved and import blocks say that the base's don't (those are history): from, a block's
// address at the base when a moved block renames it, and for the others a card's notes and its "imported" or "moved";
// away, a block the head no longer declares -> where such a moved block takes it (into a module, to an instance).
func tfMarks(b, h tfmod) (from map[string]string, notes map[string][]string, by, away map[string]string) {
	mark := func(m hblock) string { return m.typ + " " + m.attr("from") + " " + m.attr("to") + " " + m.attr("id") }
	old := map[string]bool{}
	for _, m := range b.marks {
		old[mark(m)] = true
	}
	from, notes, by, away = map[string]string{}, map[string][]string{}, map[string]string{}, map[string]string{}
	for _, m := range h.marks {
		to, f := m.attr("to"), m.attr("from")
		card, _, _ := strings.Cut(to, "[") // an instance's block, a module's for what is in it
		if s := strings.SplitN(card, ".", 3); s[0] == "module" && len(s) > 2 {
			card = s[0] + "." + s[1]
		}
		if old[mark(m)] || h.blocks[card] == nil {
			continue
		}
		at := fmt.Sprintf("`%s:%d`", path.Base(m.path), m.line)
		switch {
		case m.typ == "import":
			what := "what exists"
			if id := strings.Trim(m.attr("id"), `"`); id != "" {
				what = "the existing `" + cut(id, 80) + "`"
			}
			if to != card {
				what += " as `" + to + "`"
			}
			notes[card], by[card] = append(notes[card], "A new import block ("+at+") adopts "+what+": the apply takes it into the state instead of creating it."), "imported"
		case to == card && b.blocks[to] == nil && b.blocks[f] != nil && h.blocks[f] == nil: // a rename: compared with the base's block
			from[to] = f
		default: // from an instance, or from what the base's files don't declare
			notes[card], by[card] = append(notes[card], "A new moved block ("+at+") brings what the state holds as `"+f+"` here: the apply moves it instead of creating it."), "moved"
			if b.blocks[f] != nil && h.blocks[f] == nil {
				away[f] = to
			}
		}
	}
	for c, n := range notes {
		if len(n) > 3 {
			notes[c] = append(n[:2:2], strconv.Itoa(len(n)-2)+" more new import and moved blocks name it.")
		}
	}
	return from, notes, by, away
}

// compareMod is module dir's blocks as the PR leaves them, each with every attribute: the head's in order, then the
// removed ones. gone: an address the base declares and the head doesn't -> the card that stands for it.
func compareMod(dir string, b, h tfmod) []Resource {
	from, notes, by, away := tfMarks(b, h)
	gone := map[string]string{}
	for to, f := range from {
		gone[f] = to
	}
	for _, a := range b.order {
		if h.blocks[a] == nil && gone[a] == "" {
			gone[a] = a
		}
	}
	known := func(a string) bool { return h.blocks[a] != nil || gone[a] != "" }
	var out []Resource
	for _, a := range h.order {
		hb, bb := h.blocks[a], b.blocks[cmp.Or(from[a], a)]
		r := Resource{Dir: dir, Addr: a, Was: from[a], Path: hb.path, Line: hb.line, Notes: notes[a], By: by[a]}
		was := map[string]hattr{}
		if bb != nil {
			for _, x := range bb.attrs {
				was[x.name] = x
			}
		}
		for _, x := range hb.attrs {
			at := Attr{Name: x.name, Value: x.val, Line: x.line, Path: x.path}
			switch old, had := was[x.name]; {
			case bb == nil:
			case !had:
				at.State = "new"
			case old.val != x.val:
				at.State, at.Was = "changed", old.val
			case old.lit != x.lit: // the folded value reads the same; clip shows it once
				// ponytail: as written. A <<- heredoc indented anew as a whole counts too, though Terraform reads the
				// same text; cut the indentation its lines share if that shows up.
				at.State, at.Was = "changed", old.val
				r.Notes = append(r.Notes, "`"+x.name+"` changes only in its heredoc's line breaks or indentation.")
			}
			delete(was, x.name)
			for _, ref := range refs(x.code, a, known) {
				if card := gone[ref]; card == "" {
					at.Refs = append(at.Refs, ref)
				} else if card != a {
					at.Gone = append(at.Gone, card)
				}
			}
			if at.State != "" {
				r.State = "changed"
			}
			r.Attrs = append(r.Attrs, at)
		}
		if bb != nil {
			for _, x := range bb.attrs {
				if _, lost := was[x.name]; lost {
					r.Attrs = append(r.Attrs, Attr{Name: x.name, Value: x.val, State: "dropped"})
					r.State = "changed"
				}
			}
		}
		switch {
		case r.Was != "":
			r.State = "moved"
		case bb == nil:
			r.State = "new"
		case r.State == "" && r.By != "":
			r.State = "changed"
		}
		out = append(out, r)
	}
	for _, a := range b.order {
		if gone[a] != a {
			continue
		}
		r := Resource{Dir: dir, Addr: a, State: "removed", Path: b.blocks[a].path, Kept: h.kept[a], To: away[a]}
		for _, x := range b.blocks[a].attrs {
			r.Attrs = append(r.Attrs, Attr{Name: x.name, Value: x.val})
		}
		out = append(out, r)
	}
	return out
}

var (
	openCIDR = regexp.MustCompile(`(?:^|[^0-9.])0\.0\.0\.0/0|::/0`)
	// a "*" alone or anywhere in the list: ["s3:GetObject", "*"]
	wildcard = regexp.MustCompile(`(?i)\b(action|resource|principal|identifier)s?"?\s*[=:]\s*(?:\[[^\]]*?)?"\*"`)
	wildSays = map[string]string{"action": "every action is allowed", "resource": "it holds for every resource", "principal": "it holds for everyone", "identifier": "it holds for everyone"}
)

// infraRisks marks what fixed rules read from the files, without a provider's knowledge: a reference to what the head
// no longer declares (on the card it went to), and in what the PR adds or changes a "*" for actions, resources or
// principals and an address range open to everyone, outside egress.
func infraRisks(rs []Resource) {
	at := map[string]int{}
	for i, r := range rs {
		at[r.Addr] = i
	}
	add := func(i int, s string) {
		if !slices.Contains(rs[i].Risks, s) {
			rs[i].Risks = append(rs[i].Risks, s)
		}
	}
	for i, r := range rs {
		for _, a := range r.Attrs {
			for _, card := range a.Gone {
				what := "it"
				if c := rs[at[card]]; c.State == "moved" {
					what = "`" + c.Was + "`"
				}
				add(at[card], fmt.Sprintf("`%s` still names %s (`%s:%d`): the plan fails on a reference to what the files no longer declare.", r.Addr, what, path.Base(cmp.Or(a.Path, r.Path)), a.Line))
			}
			if r.State == "" || r.State == "removed" || r.State != "new" && a.State != "new" && a.State != "changed" {
				continue
			}
			leaf := a.Name[strings.LastIndex(a.Name, ".")+1:]
			wild := func(v string) (kinds []string) { // what v sets to "*", once per statement of a policy
				for _, m := range wildcard.FindAllStringSubmatch(leaf+" = "+v, -1) {
					kinds = append(kinds, strings.ToLower(m[1]))
				}
				return kinds
			}
			for _, k := range grown(wild(a.Value), wild(a.Was)) {
				add(i, fmt.Sprintf("`%s` sets %s to `*`: %s.", a.Name, k, wildSays[k]))
			}
			open := func(v string) (fams []string) { // v's open ranges, by address family
				for _, m := range openCIDR.FindAllString(v, -1) {
					fams = append(fams, pick(strings.HasSuffix(m, "::/0"), "::/0", "0.0.0.0/0"))
				}
				return fams
			}
			// a description may name the range its rule opens: the rule's own attribute says it
			if leaf != "description" && !strings.Contains(strings.ToLower(a.Name), "egress") {
				for _, f := range grown(open(a.Value), open(a.Was)) {
					add(i, fmt.Sprintf("`%s` holds `%s`: every address on the internet.", a.Name, f))
				}
			}
		}
	}
}

// grown is what now holds more often than was, each once: the "*" of a policy's new statement beside an old one's,
// the open range of a second address family.
func grown(now, was []string) (out []string) {
	n := map[string]int{}
	for _, k := range was {
		n[k]--
	}
	for _, k := range now {
		if n[k]++; n[k] == 1 {
			out = append(out, k)
		}
	}
	return out
}

// infraCards keeps of one module's blocks what the page draws: the ones the PR touches, the ones that name them and
// the resources, data sources and modules they name. Of each, the attributes worth a row: what changed, what names
// another card, a new or removed block's first ones. more: cards left out.
func infraCards(rs []Resource, room int) (out []Resource, more bool) {
	touched, named := map[string]bool{}, map[string]bool{}
	for _, r := range rs {
		touched[r.Addr] = r.State != ""
	}
	// a variable or a local a changed block reads is a card only when the PR changes it
	dep := func(x string) bool { return !strings.HasPrefix(x, "var.") && !strings.HasPrefix(x, "local.") }
	row := func(r Resource, i int, a Attr) bool {
		switch {
		case a.State != "", len(a.Gone) > 0, slices.ContainsFunc(a.Refs, func(x string) bool { return touched[x] }):
			return true
		case r.State == "":
			return false
		}
		return slices.ContainsFunc(a.Refs, dep) || (r.State == "new" || r.State == "removed") && i < maxAttrs
	}
	for _, r := range rs {
		for i, a := range r.Attrs {
			for _, x := range a.Refs {
				named[x] = named[x] || r.State != "" && row(r, i, a) && dep(x)
			}
		}
	}
	var ctx []Resource
	for _, r := range rs {
		all := len(r.Attrs)
		keep := r.Attrs[:0:0]
		for i, a := range r.Attrs {
			if row(r, i, a) {
				keep = append(keep, a)
			}
		}
		r.Attrs, r.More = keep, all-len(keep)
		switch {
		case r.State != "":
			out = append(out, r)
		case len(keep) > 0 || named[r.Addr]:
			ctx = append(ctx, r)
		}
	}
	out = append(out, ctx...)
	if len(out) > room {
		return out[:max(room, 0)], true
	}
	return out, false
}

// clip cuts v and was to what the page shows: a changed pair too long for a card's line from shortly before where the
// two part. A pair that reads the same (a heredoc whose lines moved) shows once.
func clip(v, was string) (string, string) {
	if v == was {
		was = ""
	}
	if n := len(v) - len(strings.TrimPrefix(v, commonPrefix(v, was))); was != "" && n > 40 && max(len(v), len(was)) > 46 {
		n -= 16
		for n > 0 && !utf8.RuneStart(v[n]) {
			n--
		}
		v, was = "…"+v[n:], "…"+was[n:]
	}
	cut := func(s string) string {
		if len(s) <= maxAttrVal {
			return s
		}
		n := maxAttrVal
		for n > 0 && !utf8.RuneStart(s[n]) {
			n--
		}
		return s[:n] + "…"
	}
	return cut(v), cut(was)
}

func commonPrefix(a, b string) string {
	n := 0
	for n < len(a) && n < len(b) && a[n] == b[n] {
		n++
	}
	return a[:n]
}

var (
	renameFrom = regexp.MustCompile(`(?m)^rename from (.+)$`)
	localSrc   = regexp.MustCompile(`^\s*source\s*=\s*"(\.\.?/[^"]*)"`)
)

// tfList is the Terraform files right in dirs at ref, in path order; ok false when git can't list them.
func tfList(ctx context.Context, sb *proc.Sandbox, ref string, dirs []string) (files []string, ok bool) {
	args := []string{"ls-tree", "--name-only", "-z", ref, "--"}
	for _, d := range dirs {
		args = append(args, pick(d == ".", ".", d+"/"))
	}
	out, err := proc.Run(sb.Command(ctx, sb.Repo(), nil, "git", args...))
	if err != nil {
		return nil, false
	}
	for p := range strings.SplitSeq(string(out), "\x00") {
		if tfFile(p) && slices.Contains(dirs, path.Dir(p)) && !strings.Contains(p, "\n") {
			files = append(files, p)
		}
	}
	slices.Sort(files)
	return files, true
}

// infra reads the modules whose Terraform files the diff touches, whole, at refs/base and at the head, and compares
// them block by block: a block that moves between a module's files is the same block. nil when the diff touches none;
// Cut alone when git can't list them.
// ponytail: a module is its directory; one the PR renames reads as removed and new. Pair the directories by the
// diff's renames if that shows up.
func infra(ctx context.Context, sb *proc.Sandbox, g search, raw string) *Infra {
	var dirs []string
	add := func(p string) {
		if d := path.Dir(p); tfFile(p) && !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	diff.EachFile(raw, func(p, _ string) { add(p) })
	diff.EachDeleted(raw, func(p, _ string) { add(p) })
	for _, m := range renameFrom.FindAllStringSubmatch(raw, -1) {
		add(m[1])
	}
	if len(dirs) == 0 {
		return nil
	}
	base, ok := tfList(ctx, sb, "refs/base", dirs)
	head, ok2 := tfList(ctx, sb, "HEAD", dirs)
	if !ok || !ok2 { // out of time, mostly: the page says the view is short, not that the PR touches no Terraform
		return &Infra{Cut: true}
	}
	in := &Infra{}
	var specs []string
	for _, p := range base {
		specs = append(specs, "refs/base:"+p)
	}
	for _, p := range head {
		specs = append(specs, "HEAD:"+p)
	}
	if len(specs) > maxInfraFiles {
		return &Infra{Cut: true}
	}
	texts := catFiles(ctx, sb, specs)
	unread := map[string]bool{} // a module with a file git didn't hand over would read as resources new or removed
	for _, s := range specs {
		if _, ok := texts[s]; !ok {
			_, p, _ := strings.Cut(s, ":")
			unread[path.Dir(p)], in.Cut = true, true
		}
	}
	changed := in.read(dirs, base, head, texts, unread)
	// who calls a changed module: the head's source lines with a local path that ends in its directory. All the search
	// hands over (maxHits at most): the page shows the first and counts the rest
	hits, cut := g(maxHits, "-E", "-e", `source[[:space:]]*=[[:space:]]*"\.\.?/`, "--", "*.tf", "*.tofu")
	in.Cut = in.Cut || cut
	for _, h := range hits {
		m := localSrc.FindStringSubmatch(h.Text)
		if m == nil {
			continue
		}
		if d := path.Join(path.Dir(h.Path), m[1]); changed[d] {
			if in.Calls == nil {
				in.Calls = map[string][]string{}
			}
			in.Calls[d] = append(in.Calls[d], h.at())
		}
	}
	if len(in.Resources) == 0 && !in.Cut {
		return nil
	}
	return in
}

// read compares the modules in dirs, base's files against head's (texts by "refs/base:path" and "HEAD:path"), into
// in's cards, skipping the unread; it answers which of them the PR changes. Of maxResources a module's context cards
// get what the blocks the PR touches leave, the later modules' too.
func (in *Infra) read(dirs, base, head []string, texts map[string]string, unread map[string]bool) map[string]bool {
	touched := func(rs []Resource) (n int) {
		for _, r := range rs {
			if r.State != "" {
				n++
			}
		}
		return n
	}
	mods := make([][]Resource, len(dirs))
	later := 0 // the blocks the PR touches in the modules still to come
	for i, d := range dirs {
		if unread[d] {
			continue
		}
		mods[i] = compareMod(d, module(d, base, "refs/base:", texts), module(d, head, "HEAD:", texts))
		infraRisks(mods[i])
		later += touched(mods[i])
	}
	changed := map[string]bool{}
	for i, d := range dirs {
		own, room := touched(mods[i]), maxResources-len(in.Resources)
		later -= own
		rs, more := infraCards(mods[i], max(room-later, min(own, room)))
		in.Cut = in.Cut || more
		changed[d] = own > 0 // also when the cards before it left it no room: its callers still count
		for k := range rs {
			for j, a := range rs[k].Attrs {
				rs[k].Attrs[j].Value, rs[k].Attrs[j].Was = clip(a.Value, a.Was)
			}
		}
		in.Resources = append(in.Resources, rs...)
	}
	return changed
}

// infView is Changes, Infrastructure. The legend names only what the cards show.
type infView struct {
	Lead                                       string
	List                                       []infList // above a canvas too large for one view
	Cards                                      []infCard
	Calls                                      []infCall
	Uses, Gone, New, Changed, Removed, Context bool
	Cut                                        bool
}

// infCard is a block's card. Kind is a schema card's: "created", "changed", "dropped", "context".
type infCard struct {
	ID, Kind, Chip, Icon, Addr string
	Dir                        string
	Listed                     bool   // the list above the canvas goes to it
	Open                       bool   // the canvas under that list opens on it: marked, as its entry in the list
	Rank                       int    // its place in a row of that list: 0 what an apply manages, 1 a data source, 2 the rest
	Path, Label, Href          string // its file: Path and Line when the page shows the line, else Href when it shows the file
	Line                       int
	Notes                      []string
	Rows                       []infRow
	More                       int
	Risks                      []string
}

// infRow is an attribute's row. Ref: the ids of the cards its value names, Ln what each line says: "uses", or
// "names" for a card the head no longer declares.
type infRow struct {
	Attr
	Sign, Path, Ref, Ln string
}

// infList is a module's blocks in the list above the canvas, a row for what the PR does to them: a click goes to the
// card. What an apply takes away or changes comes first, the new last, and in a row what it manages before the rest.
type infList struct {
	Dir  string
	Rows []infListRow
}

type infListRow struct {
	Kind, Chip string // a card's
	Cards      []infCard
}

// infChips is what a PR does to a block, in that list's order: what an apply takes away or changes first.
var infChips = []string{"removed", "changed", "moved", "imported", "new"}

// infOpen is the card the canvas under a list opens on: of what the PR does most to, what an apply manages. The list's
// entry for it is marked as the card is.
func infOpen(list []infList) string {
	var open *infCard
	at := [2]int{}
	for _, l := range list {
		for _, r := range l.Rows {
			if k := [2]int{slices.Index(infChips, r.Chip), r.Cards[0].Rank}; open == nil || slices.Compare(k[:], at[:]) < 0 {
				open, at = &r.Cards[0], k
			}
		}
	}
	if open == nil {
		return ""
	}
	open.Open = true
	return open.ID
}

// infBlocks is that list; nil while the canvas shows its cards in one view.
func infBlocks(cards []infCard, dirs []string) []infList {
	if len(cards) <= 8 { // ponytail: a count, not what the laid canvas fits; measure the canvas if the guess is off
		return nil
	}
	var out []infList
	for _, d := range dirs {
		l := infList{Dir: d}
		for _, chip := range infChips {
			row := infListRow{Chip: chip}
			for _, c := range cards {
				if c.Dir == d && c.Chip == chip {
					row.Kind, row.Cards = c.Kind, append(row.Cards, c)
				}
			}
			if len(row.Cards) > 0 {
				slices.SortStableFunc(row.Cards, func(a, b infCard) int { return cmp.Compare(a.Rank, b.Rank) })
				l.Rows = append(l.Rows, row)
			}
		}
		if len(l.Rows) > 0 {
			out = append(out, l)
		}
	}
	return out
}

type infCall struct {
	Dir  string
	At   []dbUse // Name the place, Href its link when the page shows the file
	More int     // the callers past maxPlaces
}

// infIcon is a card's icon by what its address starts with; a resource's is the default.
var infIcon = map[string]string{"data": "search", "module": "folder", "var": "variable", "local": "parentheses", "output": "arrow-up-right", "provider": "workflow", "terraform": "workflow"}

// infRows is a card's rows: each attribute, and the cards it names (ids: dir + " " + address -> a card's id).
func (v *view) infRows(iv *infView, r Resource, self string, ids map[string]string) []infRow {
	var rows []infRow
	for _, a := range r.Attrs {
		row := infRow{Attr: a, Sign: signs[a.State], Path: cmp.Or(a.Path, r.Path)}
		if v.files[row.Path] == nil {
			row.Line = 0
		}
		var ref, ln []string
		link := func(addrs []string, says string) {
			for _, x := range addrs {
				if id := ids[r.Dir+" "+x]; id != "" && id != self {
					ref, ln = append(ref, id), append(ln, says)
				}
			}
		}
		link(a.Refs, "uses")
		link(a.Gone, "names")
		iv.Uses = iv.Uses || slices.Contains(ln, "uses")
		iv.Gone = iv.Gone || slices.Contains(ln, "names")
		row.Ref, row.Ln = strings.Join(ref, " "), strings.Join(ln, " ")
		rows = append(rows, row)
	}
	return rows
}

// infrastructure is Changes, Infrastructure; nil when the PR touches no Terraform or OpenTofu module.
func (v *view) infrastructure() *infView {
	if v.Infra == nil {
		return nil
	}
	iv := &infView{Cut: v.Infra.Cut}
	ids := map[string]string{} // dir + " " + address -> its card's id
	used := map[string]bool{}
	var dirs []string
	for _, r := range v.Infra.Resources {
		id := "tf-" + slug(r.Dir+"-"+r.Addr)
		for n := 2; used[id]; n++ {
			id = "tf-" + slug(r.Dir+"-"+r.Addr) + "-" + strconv.Itoa(n)
		}
		used[id], ids[r.Dir+" "+r.Addr] = true, id
		if !slices.Contains(dirs, r.Dir) {
			dirs = append(dirs, r.Dir)
		}
	}
	count := map[string]int{}
	for _, r := range v.Infra.Resources {
		c := infCard{ID: ids[r.Dir+" "+r.Addr], Dir: r.Dir, Addr: r.Addr, Path: r.Path, Line: r.Line, More: r.More, Risks: r.Risks}
		c.Label = pick(len(dirs) > 1, r.Path, path.Base(r.Path))
		if v.files[r.Path] == nil || r.Line == 0 {
			c.Line, c.Href = 0, v.fileHref(r.Path)
		}
		kind, _, dotted := strings.Cut(r.Addr, ".")
		c.Icon, c.Rank = cmp.Or(infIcon[kind], "braces"), 2
		// what an apply destroys: a resource, and a module's
		managed := dotted && (infIcon[kind] == "" || kind == "module")
		switch {
		case strings.HasSuffix(r.Addr, ".tfvars"):
			c.Icon, managed = "list", false
		case managed:
			c.Rank = 0
		case kind == "data":
			c.Rank = 1
		}
		state := r.State
		if r.By != "" && (state == "new" || state == "changed") {
			state = r.By
		}
		count[state]++
		switch state {
		case "new":
			c.Kind, c.Chip, iv.New = "created", "new", true
		case "changed":
			c.Kind, c.Chip, iv.Changed = "changed", "changed", true
		case "moved", "imported":
			c.Kind, c.Chip, iv.Changed = "changed", state, true
			if r.Was != "" {
				c.Notes = append(c.Notes, "Moved from `"+r.Was+"` by a moved block: the object stays.")
			}
		case "removed":
			c.Kind, c.Chip, iv.Removed = "dropped", "removed", true
			switch {
			case r.Kept:
				c.Notes = append(c.Notes, "A removed block takes it out of the state: the object stays.")
			case r.To != "":
				c.Notes = append(c.Notes, "A new moved block takes it to `"+r.To+"`: the object stays.")
			case managed:
				c.Notes = append(c.Notes, "Gone from the files: the next apply destroys what it manages.")
			}
		default:
			c.Kind, c.Chip, iv.Context = "context", "outside this PR", true
		}
		c.Notes = append(c.Notes, r.Notes...)
		c.Rows = v.infRows(iv, r, c.ID, ids)
		iv.Cards = append(iv.Cards, c)
	}
	if iv.List = infBlocks(iv.Cards, dirs); iv.List != nil {
		open := infOpen(iv.List)
		for i, c := range iv.Cards {
			iv.Cards[i].Listed, iv.Cards[i].Open = c.Kind != "context", c.ID == open
		}
	}
	var parts []string
	for _, s := range []string{"new", "changed", "imported", "moved", "removed"} {
		if count[s] > 0 {
			parts = append(parts, strconv.Itoa(count[s])+" "+s)
		}
	}
	if len(parts) > 0 {
		iv.Lead = join(parts) + " in " + plural(len(dirs), "module", "modules") + "."
	}
	for _, d := range slices.Sorted(maps.Keys(v.Infra.Calls)) { // a module past the cards' cap has callers too
		call := infCall{Dir: d}
		for k, at := range v.Infra.Calls[d] {
			if k == maxPlaces {
				call.More = len(v.Infra.Calls[d]) - k
				break
			}
			call.At = append(call.At, dbUse{Name: at, Href: v.placeHref(at)})
		}
		iv.Calls = append(iv.Calls, call)
	}
	return iv
}
