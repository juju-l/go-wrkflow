package v1

/* import */
///
type InstanceQuery struct {
	TemplateID TemplateID
	Status     InstanceStatus
	Keyword    string
	Page       int
	Size       int
}

type Repository interface {
	SaveTemplate(tpl *TemplateRecord) error
	LoadTemplate(id TemplateID, version string, description string) (*TemplateRecord, error)
	QueryTemplates(id TemplateID) ([]*TemplateRecord, error)

	SaveInstance(inst *InstanceRecord) error
	LoadInstance(id InstanceID) (*InstanceRecord, error)
	QueryInstances(q InstanceQuery) ([]*InstanceRecord, error)
	CountInstances(q InstanceQuery) (int, error)

	SaveNodeState(node *NodeRecord) error
	LoadNodeStates(id InstanceID) ([]*NodeRecord, error)

	SaveContext(id InstanceID, vars map[string]any) error
}
