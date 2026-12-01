package report

import (
	"context"
	"diffharbor/internal/proc"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestHCLBlocks(t *testing.T) {
	src := `# a comment with resource "x" "y" {
resource "aws_sqs_queue" "orders" { # trailing
  name = "orders-${var.env}-${local.names["q"]}" // after
  tags = {
    Team = "shop" /* inline */
    Note = "see aws_sqs_queue.old }"
  }
  policy = <<-EOT
    { "Resource": "${aws_sqs_queue.dead.arn}", "x": "}" }
  EOT
  redrive { dead = aws_sqs_queue.dead.arn }
  ingress { port = 1 }
  ingress { port = 2 }
  versioning {}
  count = var.on == true ? 1 : 0
}
locals {
  names = { q = "orders" }
  both  = "$${not.this} ${module.net.id}"
}
moved {
  from = aws_sqs_queue.a
  to   = aws_sqs_queue.orders
}
import { to = aws_sqs_queue.orders }
}
variable "env" { default = "dev" }
`
	got := map[string][]string{}
	var order []string
	for _, b := range hclBlocks("m/main.tf", src) {
		order = append(order, b.typ+" "+b.addr)
		for _, a := range b.attrs {
			got[b.addr] = append(got[b.addr], a.name+" = "+a.val)
		}
	}
	if want := "resource aws_sqs_queue.orders|local local.names|local local.both|moved |import |variable var.env"; strings.Join(order, "|") != want {
		t.Errorf("blocks: %q, want %q", strings.Join(order, "|"), want)
	}
	want := []string{
		`name = "orders-${var.env}-${local.names["q"]}"`,
		`tags = { Team = "shop" Note = "see aws_sqs_queue.old }" }`,
		`policy = { "Resource": "${aws_sqs_queue.dead.arn}", "x": "}" }`,
		`redrive.dead = aws_sqs_queue.dead.arn`,
		`ingress.port = 1`,
		`ingress[1].port = 2`,
		`versioning = {}`,
		`count = var.on == true ? 1 : 0`,
	}
	if !reflect.DeepEqual(got["aws_sqs_queue.orders"], want) {
		t.Errorf("attrs:\n%s\nwant\n%s", strings.Join(got["aws_sqs_queue.orders"], "\n"), strings.Join(want, "\n"))
	}
	b := hclBlocks("m/main.tf", src)[0]
	if b.line != 2 || b.attrs[2].line != 8 || b.attrs[3].line != 11 {
		t.Errorf("lines: block %d, policy %d, redrive %d", b.line, b.attrs[2].line, b.attrs[3].line)
	}
	// a string's text names nothing, its ${…} does; a heredoc's too
	known := func(string) bool { return true }
	for i, want := range [][]string{{"var.env", "local.names"}, nil, {"aws_sqs_queue.dead"}, {"aws_sqs_queue.dead"}} {
		if r := refs(b.attrs[i].code, b.addr, known); !reflect.DeepEqual(r, want) {
			t.Errorf("refs of %s: %v, want %v", b.attrs[i].name, r, want)
		}
	}
	if r := refs(hclBlocks("m/main.tf", src)[2].attrs[0].code, "", known); !reflect.DeepEqual(r, []string{"module.net"}) {
		t.Errorf("refs of local.both: %v", r)
	}
	// what isn't HCL ends: no loop, no panic
	for _, s := range []string{"", "}", `a = "`, `a = "${`, "x {", "a = <<EOT\n", "= = =", `r "a" "b" { x = [1,`, "/* open", strings.Repeat("a {", 100)} {
		hclBlocks("x.tf", s)
	}
	if v := hclBlocks("env/prod.tfvars", "size = 3\nzones = [\n  \"a\",\n]\n"); len(v) != 1 || v[0].addr != "prod.tfvars" || len(v[0].attrs) != 2 || v[0].attrs[1].val != `[ "a", ]` {
		t.Errorf("tfvars: %+v", v)
	}
}

func TestInfra(t *testing.T) {
	sb, raw := staticRepo(t, map[string]string{
		"infra/main.tf": `resource "aws_sqs_queue" "orders" {
  name = "orders"
  visibility_timeout_seconds = 30
}
resource "aws_sqs_queue" "legacy" {
  name = "legacy"
}
resource "aws_ssm_parameter" "url" {
  name  = "/shop/url"
  value = "https://x"
}
resource "aws_iam_role" "api" {
  name = "api"
}
import {
  to = aws_sqs_queue.orders
  id = "old"
}
`,
		"infra/iam.tf": `resource "aws_iam_role_policy" "api" {
  role   = aws_iam_role.api.id
  policy = jsonencode({ Statement = [{ Action = "sqs:SendMessage", Resource = aws_sqs_queue.orders.arn }] })
}
output "legacy_url" {
  value = aws_sqs_queue.legacy.url
}
output "param" {
  value = aws_ssm_parameter.url.name
}
`,
		"live/prod/main.tf": "module \"shop\" {\n  source = \"../../infra\"\n}\n",
		"other/main.tf":     "resource \"null_resource\" \"x\" {}\n",
	}, map[string]string{
		// orders changes, legacy goes (an output still names it), url moves to queue.tf untouched and is renamed by a
		// moved block, a queue is new and a moved block brings it from an instance, a new import block adopts the role
		"infra/main.tf": `resource "aws_sqs_queue" "orders" {
  name = "orders"
  visibility_timeout_seconds = 60
}
resource "aws_iam_role" "api" {
  name = "api"
}
import {
  to = aws_sqs_queue.orders
  id = "old"
}
`,
		"infra/queue.tf": `resource "aws_sqs_queue" "dead" {
  name = "dead"
}
resource "aws_ssm_parameter" "shop_url" {
  name  = "/shop/url"
  value = "https://x"
}
moved {
  from = aws_ssm_parameter.url
  to   = aws_ssm_parameter.shop_url
}
moved {
  from = aws_sqs_queue.all["dead"]
  to   = aws_sqs_queue.dead
}
import {
  to = aws_iam_role.api
  id = "api"
}
`,
		"infra/iam.tf": `resource "aws_iam_role_policy" "api" {
  role   = aws_iam_role.api.id
  policy = jsonencode({ Statement = [{ Action = "sqs:SendMessage", Resource = "*" }] })
}
output "legacy_url" {
  value = aws_sqs_queue.legacy.url
}
output "param" {
  value = aws_ssm_parameter.url.name
}
`,
	})
	defer func(pi bool) { proc.AsPi = pi }(proc.AsPi)
	proc.AsPi = false
	ctx := context.Background()
	in := infra(ctx, sb, func(limit int, args ...string) ([]hit, bool) { return grepHead(ctx, sb, limit, args...) }, raw)
	if in == nil || in.Cut {
		t.Fatalf("infra: %+v", in)
	}
	got := map[string]string{}
	risks, notes := map[string][]string{}, map[string][]string{}
	for _, r := range in.Resources {
		notes[r.Addr] = append([]string{r.By}, r.Notes...)
		var attrs []string
		for _, a := range r.Attrs {
			attrs = append(attrs, strings.TrimSpace(a.State+" "+a.Name)+pick(len(a.Refs) > 0, " ->"+strings.Join(a.Refs, ","), "")+pick(len(a.Gone) > 0, " !"+strings.Join(a.Gone, ","), ""))
		}
		got[r.Addr] = r.State + ": " + strings.Join(attrs, "; ")
		risks[r.Addr] = r.Risks
	}
	want := map[string]string{
		"aws_sqs_queue.orders":       "changed: changed visibility_timeout_seconds",
		"aws_sqs_queue.dead":         "new: name",
		"aws_ssm_parameter.shop_url": "moved: ",
		"aws_iam_role_policy.api":    "changed: role ->aws_iam_role.api; changed policy",
		"aws_iam_role.api":           "changed: ",
		"aws_sqs_queue.legacy":       "removed: name",
		"output.legacy_url":          ": value !aws_sqs_queue.legacy",
		"output.param":               ": value !aws_ssm_parameter.shop_url",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("resources:\n%v\nwant\n%v", got, want)
	}
	if r := risks["aws_sqs_queue.legacy"]; len(r) != 1 || !strings.HasPrefix(r[0], "`output.legacy_url` still names it (`iam.tf:6`)") {
		t.Errorf("legacy risks: %v", r)
	}
	if r := risks["aws_ssm_parameter.shop_url"]; len(r) != 1 || !strings.Contains(r[0], "output.param") {
		t.Errorf("moved risks: %v", r)
	}
	if r := risks["aws_iam_role_policy.api"]; len(r) != 1 || r[0] != "`policy` sets resource to `*`: it holds for every resource." {
		t.Errorf("policy risks: %v", r)
	}
	// a new import or moved block says the apply creates nothing; the base's import block is history
	if n := notes["aws_iam_role.api"]; !reflect.DeepEqual(n, []string{"imported", "A new import block (`queue.tf:16`) adopts the existing `api`: the apply takes it into the state instead of creating it."}) {
		t.Errorf("imported: %q", n)
	}
	if n := notes["aws_sqs_queue.dead"]; !reflect.DeepEqual(n, []string{"moved", "A new moved block (`queue.tf:12`) brings what the state holds as `aws_sqs_queue.all[\"dead\"]` here: the apply moves it instead of creating it."}) {
		t.Errorf("moved in: %q", n)
	}
	if n := notes["aws_sqs_queue.orders"]; !reflect.DeepEqual(n, []string{""}) {
		t.Errorf("an import block of the base: %q", n)
	}
	if c := in.Calls; !reflect.DeepEqual(c, map[string][]string{"infra": {"live/prod/main.tf:2"}}) {
		t.Errorf("calls: %v", c)
	}
	if in := infra(ctx, sb, nil, "diff --git a/README.md b/README.md\n--- a/README.md\n+++ b/README.md\n@@ -1 +1 @@\n-a\n+b\n"); in != nil {
		t.Errorf("no Terraform file: %+v", in)
	}
	// git can't list the modules (out of time): the section stays and says it is short
	done, cancel := context.WithCancel(ctx)
	cancel()
	if in := infra(done, sb, nil, raw); in == nil || !in.Cut || len(in.Resources) != 0 {
		t.Errorf("no listing: %+v", in)
	}
}

// The fixed rules read a "*" anywhere in a list and name the range that is open, IPv6's too; egress and a path's /*
// are none.
func TestInfraRisks(t *testing.T) {
	rs := []Resource{{Addr: "aws_iam_policy.p", State: "new", Attrs: []Attr{
		{Name: "statement.actions", Value: `["s3:GetObject", "*"]`},
		{Name: "statement.resources", Value: `[aws_s3_bucket.b.arn, "${aws_s3_bucket.b.arn}/*"]`},
		{Name: "ingress.ipv6_cidr_blocks", Value: `["::/0"]`},
		{Name: "ingress.cidr_blocks", Value: `["10.0.0.0/8", "0.0.0.0/0"]`},
		{Name: "egress.cidr_blocks", Value: `["0.0.0.0/0"]`},
		{Name: "ingress.description", Value: `"Was open to 0.0.0.0/0"`},
	}}, {Addr: "aws_iam_role_policy.p", State: "changed", Attrs: []Attr{{
		Name: "policy", State: "changed",
		Was:   `jsonencode({ Statement = [{ Action = "s3:GetObject", Resource = "*" }] })`,
		Value: `jsonencode({ Statement = [{ Action = "*", Resource = "*" }] })`,
	}}}, {Addr: "google_compute_firewall.f", State: "changed", Attrs: []Attr{
		{Name: "source_ranges", State: "changed", Was: `["0.0.0.0/0"]`, Value: `["0.0.0.0/0", "::/0"]`},
		{
			Name: "policy", State: "changed",
			Was:   `jsonencode({ Statement = [{ Action = "ec2:Describe*", Resource = "*" }] })`,
			Value: `jsonencode({ Statement = [{ Action = "ec2:Describe*", Resource = "*" }, { Action = "s3:*", Resource = "*" }] })`,
		},
	}}}
	infraRisks(rs)
	want := []string{
		"`statement.actions` sets action to `*`: every action is allowed.",
		"`ingress.ipv6_cidr_blocks` holds `::/0`: every address on the internet.",
		"`ingress.cidr_blocks` holds `0.0.0.0/0`: every address on the internet.",
	}
	if !slices.Equal(rs[0].Risks, want) {
		t.Errorf("risks\n got %q\nwant %q", rs[0].Risks, want)
	}
	// a policy in one attribute: the "*" its resources had doesn't hide the one its actions get
	if want := []string{"`policy` sets action to `*`: every action is allowed."}; !slices.Equal(rs[1].Risks, want) {
		t.Errorf("policy risks\n got %q\nwant %q", rs[1].Risks, want)
	}
	// what was open or "*" before doesn't hide a second family's range, or a new statement's "*"
	want = []string{"`source_ranges` holds `::/0`: every address on the internet.", "`policy` sets resource to `*`: it holds for every resource."}
	if !slices.Equal(rs[2].Risks, want) {
		t.Errorf("grown risks\n got %q\nwant %q", rs[2].Risks, want)
	}
}

// A heredoc's directives name what they read, and its lines count though a card folds them. What a new moved block
// takes into a module is not destroyed.
func TestInfraHeredocMoved(t *testing.T) {
	job := "resource \"aws_instance\" \"job\" {\n  user_data = <<-EOT\n    %{ if var.on }\n    run $${var.off}\n    %{ endif }\n  EOT\n}\n"
	files := []string{"m/main.tf"}
	texts := map[string]string{
		"refs/base:m/main.tf": "variable \"on\" {}\nvariable \"off\" {}\nresource \"terraform_data\" \"a\" {}\n" + job +
			"resource \"aws_instance\" \"web\" {\n  user_data = <<EOT\nwrite_files:\n  - path: /etc/x\nEOT\n}\nlocals {\n  init = <<EOT\na:\n  b\nEOT\n}\n",
		"HEAD:m/main.tf": "module \"child\" {\n  source = \"./child\"\n}\nmoved {\n  from = terraform_data.a\n  to   = module.child.terraform_data.a\n}\n" + job +
			"resource \"aws_instance\" \"web\" {\n  user_data = <<EOT\nwrite_files:\n- path: /etc/x\nEOT\n}\nlocals {\n  init = <<EOT\na:\n b\nEOT\n}\n",
	}
	in := &Infra{}
	in.read([]string{"m"}, files, files, texts, map[string]bool{})
	by := map[string]Resource{}
	for _, r := range in.Resources {
		by[r.Addr] = r
	}
	if web := by["aws_instance.web"]; web.State != "changed" || len(web.Attrs) != 1 || web.Attrs[0].State != "changed" || web.Attrs[0].Was != "" ||
		!slices.Equal(web.Notes, []string{"`user_data` changes only in its heredoc's line breaks or indentation."}) {
		t.Errorf("a heredoc laid out anew: %+v", web)
	}
	if l := by["local.init"]; l.State != "changed" || !slices.Equal(l.Notes, []string{"`value` changes only in its heredoc's line breaks or indentation."}) {
		t.Errorf("a local's heredoc laid out anew: %+v", l)
	}
	if r := by["var.on"].Risks; len(r) != 1 || !strings.HasPrefix(r[0], "`aws_instance.job` still names it (`main.tf:9`)") {
		t.Errorf("a directive's variable: %q", r)
	}
	if off, ok := by["var.off"]; !ok || len(off.Risks) != 0 {
		t.Errorf("an escaped $${ is text, not a reference: %v %q", ok, off.Risks)
	}
	if a := by["terraform_data.a"]; a.State != "removed" || a.To != "module.child.terraform_data.a" {
		t.Errorf("moved into a module: %+v", a)
	}
	for _, c := range (&view{Data: Data{Infra: in}}).infrastructure().Cards {
		if want := []string{"A new moved block takes it to `module.child.terraform_data.a`: the object stays."}; c.Addr == "terraform_data.a" && !slices.Equal(c.Notes, want) {
			t.Errorf("its card: %q", c.Notes)
		}
	}
}

// Of the cards' room the blocks the PR touches come first, a later module's too: a module's context cards don't crowd
// them out. A module's callers past maxPlaces are counted, not dropped.
func TestInfraRoom(t *testing.T) {
	hub := func(v string) string {
		s := "resource \"null_resource\" \"hub\" {\n  triggers = { v = \"" + v + "\" }\n}\n"
		for i := range maxResources + 10 {
			s += "resource \"null_resource\" \"s" + strconv.Itoa(i) + "\" {\n  triggers = { h = null_resource.hub.id }\n}\n"
		}
		return s
	}
	x := func(v string) string {
		return "resource \"null_resource\" \"x\" {\n  triggers = { v = \"" + v + "\" }\n}\n"
	}
	files := []string{"a/main.tf", "b/main.tf"}
	texts := map[string]string{"refs/base:a/main.tf": hub("1"), "HEAD:a/main.tf": hub("2"), "refs/base:b/main.tf": x("1"), "HEAD:b/main.tf": x("2")}
	in := &Infra{}
	changed := in.read([]string{"a", "b"}, files, files, texts, map[string]bool{})
	if n := len(in.Resources); n != maxResources || !in.Cut || !changed["a"] || !changed["b"] || in.Resources[n-1].Addr != "null_resource.x" || in.Resources[n-1].State != "changed" {
		t.Errorf("%d cards, cut %v, changed %v, last %+v", len(in.Resources), in.Cut, changed, in.Resources[len(in.Resources)-1])
	}
	calls := make([]string, maxPlaces+5)
	for i := range calls {
		calls[i] = "live/" + strconv.Itoa(i) + "/main.tf:2"
	}
	iv := (&view{Data: Data{Infra: &Infra{Resources: in.Resources, Calls: map[string][]string{"b": calls}}}}).infrastructure()
	if len(iv.Calls) != 1 || len(iv.Calls[0].At) != maxPlaces || iv.Calls[0].More != 5 {
		t.Errorf("calls: %+v", iv.Calls)
	}
	// a module the cards left no room for is still one the PR changes: its callers stay
	many := func(v string) (s string) {
		for i := range maxResources {
			s += "resource \"null_resource\" \"s" + strconv.Itoa(i) + "\" {\n  triggers = { v = \"" + v + "\" }\n}\n"
		}
		return s
	}
	texts["refs/base:a/main.tf"], texts["HEAD:a/main.tf"] = many("1"), many("2")
	in = &Infra{}
	changed = in.read([]string{"a", "b"}, files, files, texts, map[string]bool{})
	if n := len(in.Resources); n != maxResources || in.Resources[n-1].Dir != "a" || !changed["b"] {
		t.Errorf("%d cards, last in %s, changed %v", n, in.Resources[n-1].Dir, changed)
	}
	iv = (&view{Data: Data{Infra: &Infra{Resources: in.Resources, Calls: map[string][]string{"b": calls[:1]}}}}).infrastructure()
	if len(iv.Calls) != 1 || iv.Calls[0].Dir != "b" {
		t.Errorf("calls past the cap: %+v", iv.Calls)
	}
}

// The list above the canvas: none while the cards fit one view; then a module a group, what an apply takes away first,
// in a row what it manages before the rest, and no card from outside the PR. The canvas opens on what the PR does most
// to, whichever module holds it, and of that on what an apply manages.
func TestInfraList(t *testing.T) {
	res := func(dir, addr, state string) Resource {
		return Resource{Dir: dir, Addr: addr, State: state, Path: dir + "/main.tf"}
	}
	rs := []Resource{
		res("a", "var.x", "new"), res("a", "data.aws_ami.x", "new"), res("a", "aws_sqs_queue.q", "new"), res("a", "aws_iam_role.gone", "removed"),
		res("a", "aws_s3_bucket.b", "changed"), res("a", "aws_sqs_queue.ctx", ""), res("b", "module.m", "new"), res("b", "local.l", "new"),
	}
	if l := (&view{Data: Data{Infra: &Infra{Resources: rs}}}).infrastructure().List; l != nil {
		t.Errorf("8 cards have a list: %v", l)
	}
	rs = append(rs, Resource{Dir: "b", Addr: "aws_db_instance.db", State: "new", By: "imported", Path: "b/main.tf"})
	iv := (&view{Data: Data{Infra: &Infra{Resources: rs}}}).infrastructure()
	var got []string
	for _, l := range iv.List {
		for _, r := range l.Rows {
			s := l.Dir + " " + r.Chip + ":"
			for _, c := range r.Cards {
				s += " " + c.Addr
			}
			got = append(got, s)
		}
	}
	want := []string{"a removed: aws_iam_role.gone", "a changed: aws_s3_bucket.b", "a new: aws_sqs_queue.q data.aws_ami.x var.x", "b imported: aws_db_instance.db", "b new: module.m local.l"}
	if !slices.Equal(got, want) {
		t.Errorf("list\n got %q\nwant %q", got, want)
	}
	for _, c := range iv.Cards {
		if c.Listed != (c.Addr != "aws_sqs_queue.ctx") {
			t.Errorf("%s: Listed %v", c.Addr, c.Listed)
		}
		if c.Open != (c.Addr == "aws_iam_role.gone") {
			t.Errorf("%s: Open %v", c.Addr, c.Open)
		}
	}
	l := []infList{
		{Dir: "a", Rows: []infListRow{{Chip: "changed", Cards: []infCard{{ID: "a-var", Rank: 2}}}, {Chip: "new", Cards: []infCard{{ID: "a-new"}}}}},
		{Dir: "b", Rows: []infListRow{{Chip: "changed", Cards: []infCard{{ID: "b-res"}}}}},
	}
	if got := infOpen(l); got != "b-res" || !l[1].Rows[0].Cards[0].Open || l[0].Rows[0].Cards[0].Open {
		t.Errorf("the canvas opens on %s, want b-res and its entry alone marked: %+v", got, l)
	}
}
