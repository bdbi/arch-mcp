package aurreview

type Snapshot struct {
	Source          string
	Revision        string
	Files           []File
	CoverageReasons []string
}

type File struct {
	Path string
	Text string
}
