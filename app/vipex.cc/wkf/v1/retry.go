package v1

/* import */
///
type Retry struct {
	Count *int `yaml:"count"`
	Interval *string `yaml:"interval"`//___
	Backoff *string `yaml:"backoff"`
}

func init () {
	//
}