package v1

/* import */
///
type Step struct {
	Meta `yaml:",inline"`
	Ext  `yaml:",inline"`
	Tasks []*Task `yaml:"tasks"`
}

func init () {
	//
}