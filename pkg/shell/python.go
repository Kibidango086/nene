package shell

type pythonRunResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
	Files    map[string]string
	Deleted  []string
}
