package v1

/* import */
///
type Executor interface {
	Name() ActionName
	SetName(name ActionName)
	Execute(ctx Context, act Act) (Output, error)
}

type Registry interface {
	Register(exec Executor)
	Unregister(name ActionName) error
	Get(name ActionName) (Executor, error)
}

func init () {
	//
}
