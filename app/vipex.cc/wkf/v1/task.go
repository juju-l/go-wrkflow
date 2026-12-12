package v1

/* import */
///
type Task struct {
	Meta `yaml:",inline"`
	Ext  `yaml:",inline"`
	Depends []*string `yaml:"depends"`
}

func init () {
	//
}