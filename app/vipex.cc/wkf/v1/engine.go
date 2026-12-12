package v1

import "io"

/* import */
///
type PageQuery struct {
	Page int
	Size int
}

type PageResult struct {
	List  []*InstanceView
	Total int
	Page  int
	Size  int
}

type Engine interface {
	ParseTemplate(reader io.Reader) (*FlowTpl, error)
	Run(tpl *FlowTpl, ctx Context) (InstanceID, error)
	Resume(instanceID InstanceID, nodeID NodeID) error
	Pause(instanceID InstanceID) error
	Terminate(instanceID InstanceID, reason string) error
	GetInstance(instanceID InstanceID) (*InstanceDetailView, error)
	ListInstances(query PageQuery) (*PageResult, error)
}
