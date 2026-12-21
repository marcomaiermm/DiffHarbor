package report

// Stand-ins for the Guide's data contract (Guide stack spec 7), defined on the data branch in guidedata.go: delete
// this file when the two merge.

type gentity struct {
	Kind, Name, Change string
	From, To           [2]int
}

type gmove struct {
	Name, From, To string
	Lines          int
	Exact          bool
}

type grange struct {
	Path       string
	From, To   int
	Summary    string
	Complexity string
	Since      bool
}
