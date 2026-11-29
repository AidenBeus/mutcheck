package execution

// processTree owns every process started by one go test invocation.
type processTree interface {
	terminate() error
	close() error
}
