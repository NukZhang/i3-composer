// Package backlogui 提供容器结构预览与工作台交互预览共用的表单。
package backlogui

import (
	_ "embed"
	"html/template"
	"slices"

	"github.com/zhangkun/i3-composer/internal/domain"
)

//go:embed forms.html
var formsSource string

type Forms struct {
	Fields                     []domain.SpecField
	Register, Lookup, ReadOnly bool
}

func ForRun(contract domain.BacklogRunContract, readOnly bool) Forms {
	forms := Forms{Fields: contract.Spec.Fields, ReadOnly: readOnly}
	for _, story := range contract.Stories {
		forms.Register = forms.Register || slices.Contains(story.Actions, "register")
		forms.Lookup = forms.Lookup || slices.Contains(story.Actions, "lookup")
	}
	return forms
}

func Template(name string) *template.Template {
	return template.Must(template.New(name).Parse(formsSource))
}
