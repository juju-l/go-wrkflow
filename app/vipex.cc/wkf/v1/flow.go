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
	// Content 为原始模板文本（运行时携带，不参与 yaml 解析），用于持久化与重启恢复时解析回模板。
	Content string `yaml:"-" json:"content"`
}

func init () {
	//
}
