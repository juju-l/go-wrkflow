package v1

/* import */
///
type FlowTpl struct {
	APIVersion *string `yaml:"apiVersion"`
	Kind *string `yaml:"kind"`
	Metadata struct {
		ID *string `yaml:"id"`
		Description *string `yaml:"description"`
		Version *string `yaml:"version"`
	} `yaml:"metadata"`
	Spec struct {
		Context *map[string]any `yaml:"context"`
		Stages []*Stage `yaml:"stages"`
		CuStates *map[string]any `yaml:"cuStates"`//___
	} `yaml:"spec"`
}

func init () {
	//
}
