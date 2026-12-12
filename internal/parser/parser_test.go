package parser

import (
	"testing"
)

const validTpl = `
apiVersion: v1
kind: Flow
metadata:
  id: order-flow
  description: 下单流程
  version: 1.0.0
spec:
  context:
    channel: web
  stages:
    - id: stage-pay
      steps:
        - id: step-check
          tasks:
            - id: task-validate
              action:
                - name: validateOrder
            - id: task-deduct
              depends: [task-validate]
              action:
                - name: deductStock
`

func TestParseValid(t *testing.T) {
	p := New()
	tpl, err := p.Parse([]byte(validTpl))
	if err != nil {
		t.Fatalf("parse valid template failed: %v", err)
	}
	if tpl.Metadata.ID == nil || *tpl.Metadata.ID != "order-flow" {
		t.Fatalf("metadata.id mismatch: %+v", tpl.Metadata)
	}
	if len(tpl.Spec.Stages) != 1 {
		t.Fatalf("stage count mismatch: %d", len(tpl.Spec.Stages))
	}
	stage := tpl.Spec.Stages[0]
	if len(stage.Steps) != 1 {
		t.Fatalf("step count mismatch: %d", len(stage.Steps))
	}
	step := stage.Steps[0]
	if len(step.Tasks) != 2 {
		t.Fatalf("task count mismatch: %d", len(step.Tasks))
	}
	if dep := step.Tasks[1].Depends; len(dep) != 1 || *dep[0] != "task-validate" {
		t.Fatalf("depends mismatch: %+v", dep)
	}
}

func TestParseMissingMeta(t *testing.T) {
	missing := `
apiVersion: v1
kind: Flow
metadata:
  id: order-flow
  description: 下单流程
spec:
  stages: []
`
	if _, err := New().Parse([]byte(missing)); err == nil {
		t.Fatal("expected error for missing metadata.version, got nil")
	}
}

func TestParseUnknownDep(t *testing.T) {
	unknown := `
apiVersion: v1
kind: Flow
metadata:
  id: order-flow
  description: 下单流程
  version: 1.0.0
spec:
  stages:
    - id: stage-pay
      steps:
        - id: step-check
          tasks:
            - id: task-a
              action:
                - name: a
            - id: task-b
              depends: [task-not-exist]
              action:
                - name: b
`
	_, err := New().Parse([]byte(unknown))
	if err == nil {
		t.Fatal("expected error for unknown dependency, got nil")
	}
}

func TestParseDuplicateStepID(t *testing.T) {
	dup := `
apiVersion: v1
kind: Flow
metadata:
  id: order-flow
  description: 下单流程
  version: 1.0.0
spec:
  stages:
    - id: stage-pay
      steps:
        - id: step-x
          tasks: []
        - id: step-x
          tasks: []
`
	if _, err := New().Parse([]byte(dup)); err == nil {
		t.Fatal("expected error for duplicate step id, got nil")
	}
}

func TestParseExtFields(t *testing.T) {
	ext := `
apiVersion: v1
kind: Flow
metadata:
  id: ext-flow
  description: 扩展字段
  version: 1.0.0
spec:
  stages:
    - id: stage-1
      steps:
        - id: step-1
          tasks:
            - id: task-1
              input: { a: 1 }
              output: { b: 2 }
              when: { c: d }
              retry: { count: 3, interval: 2s, backoff: linear }
              timeout: 30s
              isSuspend: true
              beforeAct:
                - name: pre
              action:
                - name: main
              afterAct:
                - name: post
`
	tpl, err := New().Parse([]byte(ext))
	if err != nil {
		t.Fatalf("parse ext template failed: %v", err)
	}
	task := tpl.Spec.Stages[0].Steps[0].Tasks[0]

	if task.Ext.Input == nil || (*task.Ext.Input)["a"] != 1 {
		t.Errorf("input mismatch: %+v", task.Ext.Input)
	}
	if task.Ext.Output == nil || (*task.Ext.Output)["b"] != 2 {
		t.Errorf("output mismatch: %+v", task.Ext.Output)
	}
	if task.Ext.When == nil {
		t.Errorf("when is nil")
	}
	if task.Ext.Retry == nil || task.Ext.Retry.Count == nil || *task.Ext.Retry.Count != 3 {
		t.Errorf("retry mismatch: %+v", task.Ext.Retry)
	}
	if task.Ext.Timeout == nil || *task.Ext.Timeout != "30s" {
		t.Errorf("timeout mismatch: %+v", task.Ext.Timeout)
	}
	if task.Ext.IsSuspend == nil || !*task.Ext.IsSuspend {
		t.Errorf("isSuspend mismatch: %+v", task.Ext.IsSuspend)
	}
	if len(task.Ext.BeforeAct) != 1 || *task.Ext.BeforeAct[0].Name != "pre" {
		t.Errorf("beforeAct mismatch: %+v", task.Ext.BeforeAct)
	}
	if len(task.Ext.Action) != 1 || *task.Ext.Action[0].Name != "main" {
		t.Errorf("action mismatch: %+v", task.Ext.Action)
	}
	if len(task.Ext.AfterAct) != 1 || *task.Ext.AfterAct[0].Name != "post" {
		t.Errorf("afterAct mismatch: %+v", task.Ext.AfterAct)
	}
}
