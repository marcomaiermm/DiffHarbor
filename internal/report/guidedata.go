package report

import (
	"cmp"
	"diffharbor/internal/checks"
	"diffharbor/internal/diff"
	"diffharbor/internal/review"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// gentity is a declaration a stop's hunks add, remove or change, read off the diff's lines: From is its lines in the
// old file, To in the new one, [0 0] on the side it isn't on. Change "added", "removed", "modified" or "moved".
type gentity struct {
	Kind, Name, Change string
	From, To           [2]int
	kw                 string   // its keyword's kind: a move pairs only the same
	hunks              []int    // the file's hunks it has changed lines in
	text               []string // its lines, trimmed, blank ones left out: the new side's, a removed one's the old
}

// gmove is a declaration the PR moved: removed at From, added at To ("path:line"), Lines its lines at To; Exact when
// they are the same lines, else at least moveShare of them are.
type gmove struct {
	Name, From, To string
	Lines          int
	Exact          bool
}

// grange is a hunk a stop shows, its new lines From to To: how much there is to follow in it (complexity), whether a
// push since the last review changed it, and the model's short text on it ("" for none).
type grange struct {
	Path       string
	From, To   int
	Summary    string
	Complexity string // "low", "medium", "high"
	Since      bool
}

// at is the range's place, the key of its text.
func (r grange) at() string { return r.Path + ":" + strconv.Itoa(r.From) }

// moveShare is the share of its lines a removed declaration has to keep to count as moved; moveApart the lines a move
// within one file has to cover, else it is an edit in place.
const (
	moveShare = 0.75
	moveApart = 80
)

// entities is, by path, the declarations the code and test files' hunks change, the moves among them paired.
func (v *view) entities() (map[string][]gentity, map[string][]gmove) {
	es := map[string][]gentity{}
	for p, f := range v.files {
		if e := v.fileEntities(f); len(e) > 0 {
			es[p] = e
		}
	}
	return es, pairMoves(es)
}

// fileEntities is the declarations f's changed lines are in, as changes reads them: the one a line starts, else the
// last one above it in its hunk or the hunk's header. A declaration's span runs from its first line to declEnd's,
// in the head's text or the diff's lines of each side; at least over its changed lines.
//
//nolint:gocognit // one walk over the lines, then each side's span
func (v *view) fileEntities(f *file) []gentity {
	if f.Kind != "code" && f.Kind != "test" {
		return nil
	}
	type acc struct {
		gentity
		addHead, delHead           bool
		newLo, newHi, oldLo, oldHi int
	}
	var order []string
	by := map[string]*acc{}
	headNew, headOld := map[string]int{}, map[string]int{}
	kws := map[string]string{}
	oldText, newText := map[int]string{}, map[int]string{}
	var chg []changedLine
	cur, h, next := "", -1, 0
	for _, l := range f.Lines {
		if l.Class == "hunk" {
			h, cur = h+1, ""
			if m := hunk.FindStringSubmatch(l.Text); m != nil {
				next, _ = strconv.Atoi(m[2])
				if d := decl.FindStringSubmatch(m[3]); d != nil {
					cur, kws[d[2]] = d[2], cmp.Or(kws[d[2]], d[1])
				}
			}
			continue
		}
		n, _ := strconv.Atoi(l.No)
		if l.Class != "add" {
			oldText[l.Old] = l.Text
		}
		if l.Class != "del" {
			newText[n], next = l.Text, n+1
		}
		if l.Class != "ctx" {
			chg = append(chg, changedLine{h: h, at: cmp.Or(n, next), old: l.Old, add: l.Class == "add", text: l.Text})
		}
		head := false
		if d := decl.FindStringSubmatch(l.Text); d != nil {
			cur, head = d[2], true
			kws[cur] = cmp.Or(kws[cur], d[1])
			if a := by[cur]; a != nil && far(a.addHead, a.delHead, a.newLo, a.oldLo, l, n) { // the same name far off: a move maybe
				cur += "\x00" + l.Class
			}
			if _, ok := headNew[cur]; !ok && l.Class != "del" {
				headNew[cur] = n
			}
			if _, ok := headOld[cur]; !ok && l.Class != "add" {
				headOld[cur] = l.Old
			}
		}
		if cur == "" || l.Class == "ctx" {
			continue
		}
		a := by[cur]
		if a == nil {
			name, _, _ := strings.Cut(cur, "\x00")
			a = &acc{gentity: gentity{Name: name}}
			by[cur], order = a, append(order, cur)
		}
		if !slices.Contains(a.hunks, h) {
			a.hunks = append(a.hunks, h)
		}
		if l.Class == "add" {
			a.newLo, a.newHi = lo(a.newLo, n), max(a.newHi, n)
			a.addHead = a.addHead || head
		} else {
			a.oldLo, a.oldHi = lo(a.oldLo, l.Old), max(a.oldHi, l.Old)
			a.delHead = a.delHead || head
		}
	}
	newSrc := v.Sources[f.Path]
	if newSrc == "" {
		newSrc = joinLines(newText)
	}
	oldSrc := joinLines(oldText)
	span := func(src string, head, lo, hi int) [2]int {
		if head < 1 {
			return [2]int{lo, hi}
		}
		return [2]int{min(head, cmp.Or(lo, head)), max(declEnd(src, head), hi)}
	}
	var out []gentity
	for _, k := range order {
		a := by[k]
		e := a.gentity
		switch {
		case a.addHead && !a.delHead:
			e.Change = "added"
		case a.delHead && !a.addHead:
			e.Change = "removed"
		default:
			e.Change = "modified"
		}
		if e.Change != "removed" {
			e.To = span(newSrc, cmp.Or(headNew[k], headAbove(newSrc, e.Name, cmp.Or(a.newLo, a.oldLo))), cmp.Or(a.newLo, a.oldLo), a.newHi)
			e.text = spanText(newSrc, e.To)
		}
		if e.Change != "added" {
			e.From = span(oldSrc, headOld[k], cmp.Or(a.oldLo, a.newLo), a.oldHi)
			if e.Change == "removed" {
				e.text = spanText(oldSrc, e.From)
			}
		}
		e.kw = kindOf(kws[e.Name])
		e.Kind = v.symbolKind(f.Path, e.Name, e.To[0], e.kw)
		out = append(out, e)
	}
	idx := v.indexEntities(f.Path, newSrc, chg)
	out = slices.DeleteFunc(out, func(e gentity) bool { // where the index knows a declaration, its lines are exact
		return e.Change != "removed" && slices.ContainsFunc(idx, func(x gentity) bool { return e.To[0] <= x.To[1] && x.To[0] <= e.To[1] })
	})
	return append(out, idx...)
}

// changedLine is an added or removed line of a file's diff: its hunk, its new line (a removed one's, the line after
// it), its old line.
type changedLine struct {
	h, at, old int
	add        bool
	text       string
}

// indexEntities is the declarations the index knows in path whose lines hold changed lines chg: methods too, which
// the diff's own lines don't start at the margin. Added when the PR adds it or its first line and it has no removed
// line, else modified;
// From the old lines its removed ones are on.
func (v *view) indexEntities(path, src string, chg []changedLine) []gentity {
	var out []gentity
	added := map[int]bool{}
	for _, c := range chg {
		if c.add {
			added[c.at] = true
		}
	}
	ls := strings.Split(src, "\n")
	inner := make([][2]int, len(chg)) // each changed line's innermost declaration: its span
	for k, ss := range v.Symbols {
		for _, s := range ss {
			if s.Path != path || s.Line < 1 || strings.HasPrefix(s.Kind, "field") {
				continue
			}
			e := gentity{Kind: s.Kind, Name: strings.TrimPrefix(k, s.Pkg+"."), Change: "modified", kw: kindOf(s.Kind)}
			if s.Pkg == "" {
				e.Name = k
			}
			e.To = [2]int{min(cmp.Or(s.From, s.Line), s.Line), max(s.To, s.Line)}
			if s.To < s.Line {
				e.To[1] = declEnd(src, s.Line)
			}
			// lines removed right before it are its old head only where one of them names it, else another's
			name := regexp.MustCompile(`\b` + regexp.QuoteMeta(bare(e.Name)) + `\b`)
			before := slices.ContainsFunc(chg, func(c changedLine) bool { return !c.add && c.at == e.To[0] && name.MatchString(c.text) })
			top := e.To[0] // where the added lines around its first one start: a decorator, a comment
			for added[top] {
				top--
			}
			top++
			doc := e.To[0] // where its own comments and decorators start
			for doc > 1 && doc <= len(ls) && aboveDecl(ls[doc-2]) {
				doc--
			}
			dels, old, head := 0, false, false
			for i, c := range chg {
				old = !c.add && c.at == top && top < e.To[0] && (old || name.MatchString(c.text)) // its old head, removed above those
				in := old || c.at >= e.To[0] && c.at <= e.To[1] && (c.add || c.at > e.To[0] || before)
				above := c.at >= doc && c.at <= e.To[0] && aboveDecl(c.text)
				tighter := inner[i][1] == 0 || e.To[1]-e.To[0] < inner[i][1]-inner[i][0]
				if (in || above) && tighter {
					inner[i] = e.To
				}
				if !in {
					continue
				}
				if !slices.Contains(e.hunks, c.h) {
					e.hunks = append(e.hunks, c.h)
				}
				if c.add {
					head = head || c.at == s.Line
					continue
				}
				dels++
				e.From = [2]int{lo(e.From[0], c.old), max(e.From[1], c.old)}
			}
			if e.hunks == nil {
				continue
			}
			if dels == 0 && (s.State == "new" || head) {
				e.Change = "added"
			}
			e.text = spanText(src, e.To)
			out = append(out, e)
		}
	}
	slices.SortFunc(out, func(a, b gentity) int { return cmp.Compare(a.To[0], b.To[0]) })
	own := map[[2]int]bool{} // the declarations with a changed line that is in none inside them
	for i, c := range chg {
		if strings.TrimSpace(c.text) != "" {
			own[inner[i]] = true
		}
	}
	// a type around changed methods says no more than they do, unless a line of its own changed: its first, a field
	return slices.DeleteFunc(out, func(e gentity) bool {
		if own[e.To] && e.Change == "modified" {
			return false
		}
		return slices.ContainsFunc(out, func(x gentity) bool { return x.To != e.To && e.To[0] <= x.To[0] && x.To[1] <= e.To[1] })
	})
}

// aboveDecl is whether line l, right above a declaration, is part of it: a comment or a decorator.
func aboveDecl(l string) bool {
	l = strings.TrimSpace(l)
	return strings.HasPrefix(l, "@") || commentLine.MatchString(l)
}

// far is whether line l, a declaration's first, added or removed, sits moveApart lines or more from the changed lines
// of the declaration of its name seen before it, which only the other side has: two declarations, not one edited.
func far(addHead, delHead bool, newLo, oldLo int, l line, n int) bool {
	switch l.Class {
	case "add":
		return delHead && !addHead && abs(n-oldLo) >= moveApart
	case "del":
		return addHead && !delHead && abs(l.Old-newLo) >= moveApart
	}
	return false
}

// headAbove is the line of src at or above line n where the declaration name starts, 0 for none.
func headAbove(src, name string, n int) int {
	ls := strings.Split(src, "\n")
	for i := min(n, len(ls)); i >= 1; i-- {
		if d := decl.FindStringSubmatch(ls[i-1]); d != nil {
			if d[2] == name {
				return i
			}
			return 0
		}
	}
	return 0
}

// symbolKind is the index's kind of the declaration name at path:line, the keyword's where it has none.
func (v *view) symbolKind(path, name string, line int, kw string) string {
	for k, ss := range v.Symbols {
		if k[strings.LastIndexAny(k, "./")+1:] != name {
			continue
		}
		for _, s := range ss {
			if s.Path == path && s.Line == line && s.Kind != "" {
				return s.Kind
			}
		}
	}
	return kw
}

// kindOf is what a declaration's keyword declares, in the index's words.
func kindOf(kw string) string {
	switch strings.TrimSuffix(kw, "*") {
	case "func", "function", "def", "fn", "method":
		return "function"
	case "const", "constant":
		return "constant"
	case "let", "var", "variable":
		return "variable"
	case "":
		return ""
	}
	return "type"
}

// moveEnd is a declaration that may be one end of a move: removed or added at path:at, the nth of all.
type moveEnd struct {
	*gentity
	path  string
	at, n int
	lines []string // its text's, sorted: what share reads
}

// movePair is a move's two ends and the share of their lines that match.
type movePair struct {
	r, a  *moveEnd
	share float64
}

// pairMoves pairs each removed declaration with an added one of its kind and name in another file, or the same file
// moveApart lines away, moveShare of whose lines match at least, the closest pairs first; both turn "moved". The
// move is listed at both files.
func pairMoves(es map[string][]gentity) map[string][]gmove {
	groups := map[[2]string][2][]*moveEnd{} // by kind and name: the removed ones, the added ones
	n := 0
	for _, p := range slices.Sorted(maps.Keys(es)) {
		for i := range es[p] {
			e := &es[p][i]
			if e.Change != "removed" && e.Change != "added" {
				continue
			}
			side, at := 0, e.From[0]
			if e.Change == "added" {
				side, at = 1, e.To[0]
			}
			k := [2]string{e.kw, bare(e.Name)}
			g := groups[k]
			g[side] = append(g[side], &moveEnd{gentity: e, path: p, at: at, n: n})
			groups[k], n = g, n+1
		}
	}
	var pairs []movePair
	for _, g := range groups {
		pairs = append(pairs, pairGroup(g)...)
	}
	slices.SortFunc(pairs, func(x, y movePair) int { return cmp.Or(cmp.Compare(y.share, x.share), x.r.n-y.r.n) })
	out := map[string][]gmove{}
	for _, x := range pairs {
		m := gmove{
			Name: x.r.Name, From: x.r.path + ":" + strconv.Itoa(x.r.at), To: x.a.path + ":" + strconv.Itoa(x.a.at),
			Lines: x.a.To[1] - x.a.To[0] + 1, Exact: slices.Equal(x.r.text, x.a.text),
		}
		out[x.r.path] = append(out[x.r.path], m)
		if x.a.path != x.r.path {
			out[x.a.path] = append(out[x.a.path], m)
		}
	}
	return out
}

// pairGroup is the moves among g's removed and added declarations: the pairs a walk over all of them, the closest
// first, would take. Holding all of them takes memory for removed times added, so it follows a chain instead, each
// one's closest the next: two that are each other's closest are a move, whatever the rest is.
func pairGroup(g [2][]*moveEnd) []movePair {
	if len(g[0]) == 0 || len(g[1]) == 0 {
		return nil
	}
	for _, e := range slices.Concat(g[0], g[1]) {
		e.lines = slices.Clone(e.text)
		slices.Sort(e.lines)
	}
	var out []movePair
	for _, r := range g[0] {
		if r.Change == "moved" {
			continue
		}
		chain := []*moveEnd{r} // a removed one, an added one, and so on
		for len(chain) > 0 {
			last := len(chain) - 1
			x, most := closest(chain[last], g[1-last%2])
			if x == nil { // only the first can have none: the others have the one before them
				break
			}
			if last == 0 || x != chain[last-1] {
				chain = append(chain, x)
				continue
			}
			r, a := x, chain[last]
			if last%2 == 0 {
				r, a = a, r
			}
			r.Change, a.Change = "moved", "moved"
			out, chain = append(out, movePair{r, a, most}), chain[:last-1]
		}
	}
	return out
}

// closest is the one of the other side's declarations of that most of e's lines match, moveShare at least, and that
// share: the first of several, nil for none. One already moved, or too near to be a move, is left out.
func closest(e *moveEnd, of []*moveEnd) (best *moveEnd, most float64) {
	for _, x := range of {
		if x.Change == "moved" || x.path == e.path && abs(x.at-e.at) < moveApart {
			continue
		}
		if s := share(e.lines, x.lines); s >= moveShare && s > most {
			best, most = x, s
		}
		if most == 1 {
			break
		}
	}
	return best, most
}

// bare is a declaration's name without its owner or package.
func bare(name string) string { return name[strings.LastIndex(name, ".")+1:] }

// share is the part of a's and b's lines, both sorted, the longer's count, that both have.
func share(a, b []string) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	same := 0
	for i, j := 0, 0; i < len(a) && j < len(b); {
		switch cmp.Compare(a[i], b[j]) {
		case 0:
			same, i, j = same+1, i+1, j+1
		case -1:
			i++
		default:
			j++
		}
	}
	return float64(same) / float64(max(len(a), len(b)))
}

// spanText is src's lines s[0] to s[1], trimmed, the blank ones left out.
func spanText(src string, s [2]int) []string {
	var out []string
	n := 0
	for l := range strings.SplitSeq(src, "\n") {
		if n++; n > s[1] {
			break
		}
		if t := strings.TrimSpace(l); n >= s[0] && t != "" {
			out = append(out, t)
		}
	}
	return out
}

// maxJoined is the most lines joinLines builds: a small diff can name any line.
const maxJoined = 1_000_000

// joinLines is a text with each of m's lines at its number, the others blank: what declEnd reads where no file is. ""
// when one is past maxJoined.
func joinLines(m map[int]string) string {
	n := 0
	for k := range m {
		n = max(n, k)
	}
	if n > maxJoined {
		return ""
	}
	ls := make([]string, n)
	for k, t := range m {
		if k > 0 {
			ls[k-1] = t
		}
	}
	return strings.Join(ls, "\n")
}

// branchy is a line's branching: a condition, a loop, a case, a handler, a boolean operator, a ternary.
var branchy = regexp.MustCompile(`\b(?:if|else|elif|for|foreach|while|switch|case|catch|except|match|select|when|guard|unless|until)\b|&&|\|\||\s\?\s`)

// Complexity thresholds: a hunk is high past any high bound, medium past any medium bound, else low. Changed lines are
// its added and removed ones, branches its changed lines with branchy, nesting how many indent steps its deepest
// changed line sits below the hunk's shallowest line.
const (
	medLines, highLines   = 20, 80
	medBranch, highBranch = 3, 8
	medNest, highNest     = 2, 4
)

// complexity is how much a hunk's lines ls give to follow, by changed lines, branching and nesting.
func complexity(ls []line) string {
	changed, branches, base, deep, unit := 0, 0, 1<<30, 0, 4
	for _, l := range ls {
		if strings.TrimSpace(l.Text) == "" {
			continue
		}
		in := indent(l.Text)
		base = min(base, in)
		if in%4 == 2 {
			unit = 2
		}
		if l.Class == "ctx" {
			continue
		}
		changed++
		deep = max(deep, in)
		if branchy.MatchString(l.Text) {
			branches++
		}
	}
	nest := 0
	if changed > 0 {
		nest = (deep - base) / unit
	}
	switch {
	case changed > highLines || branches >= highBranch || nest >= highNest:
		return "high"
	case changed > medLines || branches >= medBranch || nest >= medNest:
		return "medium"
	}
	return "low"
}

// hunkLines is f's lines by hunk, without the hunk's header.
func hunkLines(f *file) [][]line {
	var out [][]line
	for _, l := range f.Lines {
		if l.Class == "hunk" {
			out = append(out, nil)
		} else if len(out) > 0 {
			out[len(out)-1] = append(out[len(out)-1], l)
		}
	}
	return out
}

// guideData sets the stop's files' entities, moves and since marks and its ranges, after pick: from the hunks it
// opens, all of a file's when it opens none.
func (st *gstop) guideData(v *view, ents map[string][]gentity, moves map[string][]gmove) {
	for i := range st.Files {
		f := &st.Files[i]
		shown := f.open
		if shown == nil {
			shown = make([]int, len(f.hunks))
			for j := range shown {
				shown[j] = j
			}
		}
		for _, e := range ents[f.Path] {
			if slices.ContainsFunc(e.hunks, func(h int) bool { return slices.Contains(shown, h) }) {
				f.Entities = append(f.Entities, e)
			}
		}
		f.Moved = moves[f.Path]
		since, ok := v.Since[f.Path]
		f.Since = ok
		st.Since = st.Since || ok
		hl := hunkLines(v.files[f.Path])
		for _, j := range shown {
			if j >= len(hl) {
				continue
			}
			h := f.hunks[j]
			r := grange{Path: f.Path, From: h[0], To: h[1], Complexity: complexity(hl[j])}
			r.Summary = v.CardTexts[r.at()]
			r.Since = slices.ContainsFunc(since, func(n int) bool { return h[0] <= n && n <= h[1] })
			st.Ranges = append(st.Ranges, r)
		}
	}
}

// CardHunks is the hunks d's Guide has a card for that give something to follow: what review.CardTexts writes on. The
// stops' in reading order, then the rest, tests last. A low one's diff says it all, and a file the review skips, by
// itself or as ignored says, stays out of the model's sight here too.
func CardHunks(d Data, ignored func(string) bool) []review.Hunk {
	v := prepare(d)
	v.build()
	if v.Page.Guide == nil {
		return nil
	}
	var out, tests []review.Hunk
	seen, skip := map[string]bool{}, d.Outline.Skippable()
	texts := map[string]map[[2]int]string{} // by path
	for _, st := range v.Page.Guide.Pages() {
		for _, r := range st.Ranges {
			f := v.files[r.Path]
			if r.Complexity == "low" || f.Generated || skip[r.Path] || diff.Skip.MatchString(r.Path) || ignored(r.Path) || seen[r.at()] {
				continue
			}
			seen[r.at()] = true
			if texts[r.Path] == nil {
				texts[r.Path] = hunkTexts(f)
			}
			h := review.Hunk{At: r.at(), Diff: texts[r.Path][[2]int{r.From, r.To}]}
			if st.N > 0 {
				h.Step = st.Title + ": " + st.Why
			} else if checks.IsTest(r.Path) {
				tests = append(tests, h)
				continue
			}
			out = append(out, h)
		}
	}
	return append(out, tests...)
}

// hunkTexts is f's hunks as the diff has them, each its header first, by their hunkSpans.
func hunkTexts(f *file) map[[2]int]string {
	mark := map[string]string{"add": "+", "del": "-", "ctx": " "}
	var heads []string
	for _, l := range f.Lines {
		if l.Class == "hunk" {
			heads = append(heads, l.Text)
		}
	}
	out, spans := map[[2]int]string{}, hunkSpans(f)
	for j, ls := range hunkLines(f) {
		var b strings.Builder
		b.WriteString(heads[j])
		for _, l := range ls {
			b.WriteString("\n" + mark[l.Class] + l.Text)
		}
		out[spans[j]] = b.String()
	}
	return out
}

// SinceLines is, by path, the new lines of the PR's diff raw that the diff since, from the last reviewed head to
// this one, adds, or removes lines before (after its last one: that one); a file it deletes, renames or changes without
// lines (diff.Bares) has none, one whose change it doesn't touch no entry. A file whose change (diff.PatchIDs) is as
// was says is left out: a rebase marks nothing. nil without since.
func SinceLines(since, raw string, was map[string]string) map[string][]int {
	if since == "" {
		return nil
	}
	now := diff.PatchIDs(raw)
	shown, added := diff.RightLines(raw, true), diff.RightLines(raw, false)
	out := map[string][]int{}
	lineless := func(d string) []string {
		ps := diff.Deleted(d)
		for _, b := range diff.Bares(d) {
			ps = append(ps, b.Path)
		}
		return ps
	}
	inPR := lineless(raw)
	for _, p := range lineless(since) {
		if slices.Contains(inPR, p) {
			out[p] = nil
		}
	}
	diff.EachLine(since, func(at, l string) {
		i := strings.LastIndex(at, ":")
		p := at[:i]
		n, _ := strconv.Atoi(at[i+1:])
		if l[0] == '-' && !shown[at] {
			n--
			at = p + ":" + strconv.Itoa(n)
		}
		if was != nil && was[p] == now[p] || l[0] == ' ' || l[0] == '+' && !added[at] || l[0] == '-' && !shown[at] {
			return
		}
		if ls := out[p]; !slices.Contains(ls, n) {
			out[p] = append(ls, n)
		}
	})
	for p := range out {
		slices.Sort(out[p])
	}
	return out
}

func lo(a, b int) int {
	if a == 0 {
		return b
	}
	return min(a, b)
}
