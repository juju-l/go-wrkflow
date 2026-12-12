package v1

/* import */
///
type Ext struct {
	Input *map[string]any `yaml:"input"`
	Output *map[string]any `yaml:"output"`
	When *map[string]any `yaml:"when"`
	Retry *Retry `yaml:"retry"`
	Timeout *string `yaml:"timeout"`
	BeforeAct []*Act `yaml:"beforeAct"`
	AfterAct []*Act `yaml:"afterAct"`
	Action []*Act `yaml:"action"`
	IsSuspend *bool `yaml:"isSuspend"`
}

func init () {
	//
}
