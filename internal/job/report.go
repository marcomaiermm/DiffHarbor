package job

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"crypto/rand"
	"diffharbor/internal/forge"
	"diffharbor/internal/proc"
	"diffharbor/internal/report"
	"diffharbor/internal/review"
	"diffharbor/internal/store"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ReportURL is where the server serves reports (REPORT_URL); "" = no reports, unless a CI job writes them to a file.
var ReportURL string

// reportFile is where a CI job writes the report instead, self-contained for the CI to keep as an artifact, and the
// link the walkthrough gives it (WriteReportsTo); path "" = none.
var reportFile struct{ path, link string }

// WriteReportsTo has reviews write their report to path, linked as link, instead of the store for ReportURL: a CI job's,
// whose disk is gone after it.
func WriteReportsTo(path, link string) { ReportURL, reportFile.path, reportFile.link = "", path, link }

// writesReports reports whether a review writes a report: to the store for ReportURL, or a CI job's file.
func writesReports() bool { return ReportURL != "" || reportFile.path != "" }

// maxVersions is the reports a PR keeps, one per reviewed head: the newest.
const maxVersions = 10

// reportPath is a PR's folder in Reports: its forge's host, the repository's ID, the number. The ID survives a rename,
// and a repo recreated under the old name has another: the old one's close doesn't delete its reports. "id:" no repo
// name has. Its reports are in {secret}/ of it, as under /r/: a version is {sha}.html.gz, versions.json lists them
// newest first. An event without the ID has namePath's, not id:0 for all.
func reportPath(e *forge.Event) string {
	if e.Repository.ID == 0 {
		return namePath(e)
	}
	return fmt.Sprintf("%s/id:%d/%d", host(e), e.Repository.ID, e.PullRequest.Number)
}

// namePath is the PR's folder before reportPath took the repo's ID: by its name, whatever repo had it. Its links, in
// walkthroughs and shared, are served from there until the next report moves them (adopt) or the PR closes. Reports
// from before the secret, right in the folder, no longer resolve and go with the PR.
func namePath(e *forge.Event) string {
	return host(e) + "/" + e.Repository.FullName + "/" + strconv.Itoa(e.PullRequest.Number)
}

// host is the host of the PR's forge, from its page.
func host(e *forge.Event) string {
	h, _, _ := strings.Cut(strings.TrimPrefix(e.PullRequest.HTMLURL, "https://"), "/")
	return cmp.Or(h, "github.com")
}

// Secret is a report folder's secret, rand.Text's: 130 bits, URL-safe. Without it a report's URL is its PR's, which
// anyone guesses, and the app has no login: an exposed port or PR code on localhost read every report.
var Secret = regexp.MustCompile(`^[A-Z2-7]{26}$`)

// reportSecret is the PR's secret: the one its walkthrough holds, a new one for its first report or one edited by hand.
func reportSecret(s string) string {
	if Secret.MatchString(s) {
		return s
	}
	return rand.Text()
}

// Hide is err's text without the report secret: the stores' errors name the key.
func Hide(err error, secret string) string { return strings.ReplaceAll(err.Error(), secret, "…") }

// ReportS3 holds the reports instead of DATA_DIR when set (REPORT_S3_URL).
var ReportS3 *store.S3

// Reports holds the reports.
func Reports() store.Store {
	if ReportS3 != nil {
		return ReportS3
	}
	return disk()
}

func disk() store.Disk { return store.Disk(filepath.Join(proc.DataDir, "reports")) }

// MoveReports moves the reports DATA_DIR still holds into ReportS3, after a switch to it.
// One object at a time before the server listens; a worker pool if a big folder makes starts slow.
func MoveReports() error {
	if ReportS3 == nil {
		return nil
	}
	return disk().MoveTo(ReportS3)
}

// DeleteReports deletes a PR's reports: its code shouldn't outlive the PR. With S3, those a failed MoveReports
// left on disk too.
// namePath's too, by name: a recreated repo's PR of the old number loses those it had before the ID, a PR
// closed without a report since (adopt) and renamed keeps them under the old name; drop namePath once those closed.
func DeleteReports(e *forge.Event) error {
	err := errors.Join(Reports().DeleteAll(reportPath(e)), Reports().DeleteAll(namePath(e)))
	if ReportS3 != nil {
		err = errors.Join(err, disk().DeleteAll(reportPath(e)), disk().DeleteAll(namePath(e)))
	}
	return err
}

// Versions is a PR's reports, newest first, by their folder (reportPath/secret); none when it has no list. Any other
// error is one: taken as none, the next report would drop the list.
func Versions(path string) ([]report.Version, error) {
	b, err := Reports().Get(path + "/versions.json")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var vs []report.Version
	return vs, json.Unmarshal(b, &vs)
}

// namedDir is where the PR's reports from before the repo's ID are: the folder link names, the walkthrough's under a
// name the repo had then, or under its name now. The link is read past its /r/{host}/, not REPORT_URL: that may have
// changed since. "" for an event without the ID: its reports are there already. A link edited to another PR's folder
// moves nothing without that PR's secret, which is its reports' key anyway.
func namedDir(e *forge.Event, secret, link string) string {
	if e.Repository.ID == 0 {
		return ""
	}
	_, p, ok := strings.Cut(link, "/r/"+host(e)+"/")
	p = host(e) + "/" + p
	if !ok || !fs.ValidPath(p) || strings.Contains(p, "/id:") || !strings.HasSuffix(p, fmt.Sprintf("/%d/%s", e.PullRequest.Number, secret)) {
		return namePath(e) + "/" + secret
	}
	return p
}

// adopt moves the reports in old, from before the repo's ID, into dir, newest first with dir's, and leaves a moved
// file: /r/ redirects old's links there (Moved). A close finds them under the ID, whatever the repo was called then.
// old's versions.json goes last: until it did, the next report retries what is left.
func adopt(old, dir string) error {
	if old == "" {
		return nil
	}
	s := Reports()
	olds, err := Versions(old)
	if err != nil || len(olds) == 0 {
		return err
	}
	vs, err := Versions(dir)
	if err != nil {
		return err
	}
	for _, v := range olds {
		if slices.ContainsFunc(vs, func(n report.Version) bool { return n.SHA == v.SHA }) {
			continue
		}
		// page: none when moved before a retry and dropped since past maxVersions
		page := false
		for _, name := range []string{v.SHA + ".html.gz", v.SHA + ".html"} { // .html: from before .html.gz
			b, err := s.Get(old + "/" + name)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err == nil {
				err = s.Put(dir+"/"+name, b)
			}
			if err != nil {
				return err
			}
			page = true
		}
		if page {
			vs = append(vs, v)
		}
	}
	slices.SortStableFunc(vs, func(a, b report.Version) int { return b.At.Compare(a.At) }) // writeReport keeps maxVersions
	b, err := json.Marshal(vs)
	if err == nil {
		err = s.Put(dir+"/versions.json", b)
	}
	if err == nil { // before old's pages go: its links never 404
		err = s.Put(old+"/moved", []byte(dir))
	}
	if err != nil { // old's pages stay: the next report copies them again
		return err
	}
	for _, v := range olds {
		err = errors.Join(err, deletePage(s, old, v.SHA))
	}
	if err != nil {
		return err
	}
	return s.Delete(old + "/versions.json")
}

// deletePage deletes the version sha's page in dir, an .html.gz or one from before.
func deletePage(s store.Store, dir, sha string) error {
	var err error
	for _, name := range []string{sha + ".html.gz", sha + ".html"} {
		if e := s.Delete(dir + "/" + name); !errors.Is(e, fs.ErrNotExist) {
			err = errors.Join(err, e)
		}
	}
	return err
}

// Moved is the folder the reports in dir moved to (adopt), "" when they didn't.
func Moved(dir string) string {
	b, err := Reports().Get(dir + "/moved")
	if err != nil {
		return ""
	}
	return string(b)
}

// writeReport renders the PR's report into its secret's folder as the version of its head, and returns its URL and
// that version; "" when that fails, the review stands without it. d.Routine is this review's: an
// incremental one has none, and the last full one's line numbers may be stale.
// link is the walkthrough's last one: reports it names from before the repo's ID move here first (adopt). Until they
// did, it stays the link.
// Two reviews of a PR finishing at once can drop one's entry from versions.json; a lock per PR if it shows.
func writeReport(e *forge.Event, secret, link string, d report.Data) (string, report.Version) {
	if reportFile.path != "" {
		return writeFile(e.Key(), d)
	}
	dir, s := reportPath(e)+"/"+secret, Reports()
	if err := adopt(namedDir(e, secret, link), dir); err != nil { // the next report retries; till then link serves
		log.Println(e.Key(), "report:", Hide(err, secret))
		return link, report.Version{}
	}
	vs, err := Versions(dir)
	if err != nil {
		log.Println(e.Key(), "report:", Hide(err, secret))
		return "", report.Version{}
	}
	vs = slices.DeleteFunc(vs, func(v report.Version) bool { return v.SHA == d.SHA })
	b, now, err := report.Render(d)
	now.At = time.Now()
	vs = slices.Insert(vs, 0, now)
	keep := vs[:min(len(vs), maxVersions)]
	if err == nil { // compressed once at its best: /r/ sends it as it is
		var z bytes.Buffer
		zw, _ := gzip.NewWriterLevel(&z, gzip.BestCompression)
		_, _ = zw.Write(b)
		if err = zw.Close(); err == nil {
			err = s.Put(dir+"/"+d.SHA+".html.gz", z.Bytes())
		}
	}
	if err == nil { // after the page: a listed version always has one
		b, err = json.Marshal(keep)
	}
	if err == nil {
		err = s.Put(dir+"/versions.json", b)
	}
	if err != nil { // no page: the commit status keeps the review's own
		log.Println(e.Key(), "report:", Hide(err, secret))
		return "", report.Version{}
	}
	for _, v := range vs[len(keep):] {
		_ = deletePage(s, dir, v.SHA)
	}
	return ReportURL + "/r/" + dir, now
}

// cardTexts is the sentences on hs, the Guide's hunks, by place: those the PR's last report had, kept in cards.json
// beside the reports, and what ask writes on the others. The file keeps the sentences of this head's hunks. A CI job
// has no store: it asks for all.
func cardTexts(e *forge.Event, secret string, hs []review.Hunk, ask func([]review.Hunk) map[string]string) map[string]string {
	if len(hs) == 0 || reportFile.path != "" {
		return ask(hs)
	}
	s, name := Reports(), reportPath(e)+"/"+secret+"/cards.json"
	had := map[string]string{} // by review.Hunk.Key
	b, err := s.Get(name)
	if err == nil {
		err = json.Unmarshal(b, &had)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Println(e.Key(), "cards:", Hide(err, secret))
	}
	var fresh []review.Hunk
	for _, h := range hs {
		if had[h.Key()] == "" {
			fresh = append(fresh, h)
		}
	}
	texts, keep := ask(fresh), map[string]string{}
	for _, h := range hs {
		if t := cmp.Or(texts[h.At], had[h.Key()]); t != "" {
			texts[h.At], keep[h.Key()] = t, t
		}
	}
	if b, err = json.Marshal(keep); err == nil {
		err = s.Put(name, b)
	}
	if err != nil {
		log.Println(e.Key(), "cards:", Hide(err, secret))
	}
	return texts
}

// writeFile writes the report to reportFile's path with what it loads inside it (report.Offline) and returns its link;
// "" when that fails, as writeReport. One version: the CI keeps a report per run, and no server lists the others.
func writeFile(key string, d report.Data) (string, report.Version) {
	d.File = true
	b, now, err := report.Render(d)
	if err == nil {
		err = os.WriteFile(reportFile.path, report.Offline(b, d.Themes.Light, d.Themes.Dark), 0o644)
	}
	if err != nil {
		log.Println(key, "report:", err)
		return "", report.Version{}
	}
	return reportFile.link, now
}
