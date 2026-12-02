package report

import (
	"cmp"
	"slices"

	"diffharbor/internal/review"
)

// guide is the Guide view (Guide spec 1): the change in the review's steps, one page each, after an overview.
type guide struct {
	Story review.Story
	Stops []gstop
}

// gstop is a step of the reading order as a page: the guide's texts, its files, what outside the PR names its
// changed declarations, the findings in its files.
type gstop struct {
	N                        int
	Title, Why, Check        string
	IO                       *review.StepIO
	Background, Detail       string
	Files                    []gfile
	Reach                    []greach
	NReach                   int // places outside the PR in all, tests left out
	Findings                 []*card
	Blockers, Majors, Minors int
	Nits                     int // apart from the minors, as the findings label them
}

type gfile struct {
	Path     string
	Add, Del int
}

// greach is a changed declaration of the stop and how many places outside the PR name it.
type greach struct {
	Name, Path string
	N          int
}

const maxGuideReach = 5

// guideView is the Guide of v's reading order; nil without one (a PR the guide pass gave no steps).
func (v *view) guideView() *guide {
	if len(v.Flow) == 0 || v.NSteps == 0 {
		return nil
	}
	g := &guide{Story: v.Story}
	for i, vs := range v.Steps[:v.NSteps] { // a step's texts and files from one Flow entry, numbered as the report's
		fs := v.Flow[vs.Flow-1]
		st := gstop{N: i + 1, Title: fs.Title, Why: fs.Why, Check: fs.Check, IO: fs.IO, Background: fs.Background, Detail: fs.Detail}
		in := map[string]bool{}
		for _, f := range vs.Files {
			in[f.Path] = true
			st.Files = append(st.Files, gfile{f.Path, f.Add, f.Del})
		}
		for name, ss := range v.Symbols {
			for _, s := range ss {
				if in[s.Path] && s.State != "" && s.NOutside > s.NOutsideTests {
					n := s.NOutside - s.NOutsideTests
					st.Reach, st.NReach = append(st.Reach, greach{name, s.Path, n}), st.NReach+n
				}
			}
		}
		slices.SortFunc(st.Reach, func(a, b greach) int { return cmp.Or(cmp.Compare(b.N, a.N), cmp.Compare(a.Name, b.Name)) })
		st.Reach = st.Reach[:min(len(st.Reach), maxGuideReach)]
		for _, k := range v.found {
			if !slices.ContainsFunc(k.Paths, func(p string) bool { return in[p] }) { // Place is the part's label, not the path
				continue
			}
			st.Findings = append(st.Findings, k)
			switch k.Sev {
			case "critical":
				st.Blockers++
			case "major":
				st.Majors++
			case "nit":
				st.Nits++
			default:
				st.Minors++
			}
		}
		g.Stops = append(g.Stops, st)
	}
	return g
}
