package v1

/* import */
///
type Stage struct {
	Meta `yaml:",inline"`
	Ext  `yaml:",inline"`
	Steps []*Step `yaml:"steps"`
}

func init () {
	//
}