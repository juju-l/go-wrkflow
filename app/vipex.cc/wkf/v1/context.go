package v1

/* import */
///
type Context interface {
	Get(key string) (any, bool)
	NodeOutput(nodeID NodeID) (Output, bool)
	Input() map[string]any
	Done() <-chan struct{}
	Err() error
}

func init () {
	//
}
