package parser

import (
	"errors"
	"fmt"

	"gopkg.in/yaml.v3"

	"vipex.cc/wkf/app/vipex.cc/wkf/v1"
)

// Parser 模板解析与校验：YAML 反序列化、结构校验、依赖校验
type Parser struct{}

func New() *Parser {
	return &Parser{}
}

// Parse 解析 YAML 字节为 FlowTpl，并在解析后执行校验
func (p *Parser) Parse(data []byte) (*v1.FlowTpl, error) {
	tpl := &v1.FlowTpl{}
	if err := yaml.Unmarshal(data, tpl); err != nil {
		return nil, fmt.Errorf("unmarshal template: %w", err)
	}
	if err := p.Validate(tpl); err != nil {
		return nil, err
	}
	return tpl, nil
}

// Validate 结构与依赖校验
func (p *Parser) Validate(tpl *v1.FlowTpl) error {
	if tpl == nil {
		return errors.New("template is nil")
	}

	var errs []error

	if tpl.APIVersion == nil || *tpl.APIVersion == "" {
		errs = append(errs, errors.New("apiVersion is required"))
	}
	if tpl.Kind == nil || *tpl.Kind == "" {
		errs = append(errs, errors.New("kind is required"))
	}
	if tpl.Metadata.ID == nil || *tpl.Metadata.ID == "" {
		errs = append(errs, errors.New("metadata.id is required"))
	}
	if tpl.Metadata.Description == nil || *tpl.Metadata.Description == "" {
		errs = append(errs, errors.New("metadata.description is required"))
	}
	if tpl.Metadata.Version == nil || *tpl.Metadata.Version == "" {
		errs = append(errs, errors.New("metadata.version is required"))
	}

	for i, stage := range tpl.Spec.Stages {
		p.validateStage(stage, fmt.Sprintf("stage[%d]", i), &errs)
	}

	return errors.Join(errs...)
}

func (p *Parser) validateStage(stage *v1.Stage, path string, errs *[]error) {
	if stage == nil {
		*errs = append(*errs, fmt.Errorf("%s: stage is nil", path))
		return
	}
	if stage.Meta.ID == nil || *stage.Meta.ID == "" {
		*errs = append(*errs, fmt.Errorf("%s: meta.id is required", path))
	}

	stepIDs := make(map[string]bool, len(stage.Steps))
	for i, step := range stage.Steps {
		stepPath := fmt.Sprintf("%s.step[%d]", path, i)
		p.validateStep(step, stepPath, stepIDs, errs)
	}
}

func (p *Parser) validateStep(step *v1.Step, path string, siblingIDs map[string]bool, errs *[]error) {
	if step == nil {
		*errs = append(*errs, fmt.Errorf("%s: step is nil", path))
		return
	}
	if step.Meta.ID == nil || *step.Meta.ID == "" {
		*errs = append(*errs, fmt.Errorf("%s: meta.id is required", path))
	} else if siblingIDs[*step.Meta.ID] {
		*errs = append(*errs, fmt.Errorf("%s: duplicate step id %q", path, *step.Meta.ID))
	}
	siblingIDs[stepID(step)] = true

	taskIDs := make(map[string]bool, len(step.Tasks))
	for i, task := range step.Tasks {
		taskPath := fmt.Sprintf("%s.task[%d]", path, i)
		p.validateTask(task, taskPath, taskIDs, errs)
	}
}

func (p *Parser) validateTask(task *v1.Task, path string, siblingIDs map[string]bool, errs *[]error) {
	if task == nil {
		*errs = append(*errs, fmt.Errorf("%s: task is nil", path))
		return
	}
	if task.Meta.ID == nil || *task.Meta.ID == "" {
		*errs = append(*errs, fmt.Errorf("%s: meta.id is required", path))
	} else if siblingIDs[*task.Meta.ID] {
		*errs = append(*errs, fmt.Errorf("%s: duplicate task id %q", path, *task.Meta.ID))
	}
	siblingIDs[taskID(task)] = true

	for _, dep := range task.Depends {
		if dep == nil || *dep == "" {
			*errs = append(*errs, fmt.Errorf("%s: empty dependency reference", path))
			continue
		}
		if !siblingIDs[*dep] {
			*errs = append(*errs, fmt.Errorf("%s: dependency %q not found in sibling tasks", path, *dep))
		}
	}

	p.validateActs(task.Ext.BeforeAct, path+".beforeAct", errs)
	p.validateActs(task.Ext.Action, path+".action", errs)
	p.validateActs(task.Ext.AfterAct, path+".afterAct", errs)
}

func (p *Parser) validateActs(acts []*v1.Act, path string, errs *[]error) {
	for i, act := range acts {
		actPath := fmt.Sprintf("%s[%d]", path, i)
		if act == nil {
			*errs = append(*errs, fmt.Errorf("%s: act is nil", actPath))
			continue
		}
		if act.Name == nil || *act.Name == "" {
			*errs = append(*errs, fmt.Errorf("%s: act.name is required", actPath))
		}
	}
}

func stepID(step *v1.Step) string {
	if step.Meta.ID == nil {
		return ""
	}
	return *step.Meta.ID
}

func taskID(task *v1.Task) string {
	if task.Meta.ID == nil {
		return ""
	}
	return *task.Meta.ID
}
