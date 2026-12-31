package items

import (
	"fmt"
	"strings"
)

// Decision is optional on disk so pre-existing items remain readable.
type Decision struct {
	Question  string   `json:"question"`
	Options   []Option `json:"options,omitempty"`
	Recommend string   `json:"recommend,omitempty"`
	FreeText  bool     `json:"free_text"`
}
type Option struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

var ErrDecisionRequired = fmt.Errorf("decision_needed requires --question and either --option 'label: consequence' (repeatable) or --free-text")

// ValidateDecision requires an explicit free-text mode without options.
// With choices, custom answers are always allowed.
func ValidateDecision(kind string, d *Decision) (*Decision, error) {
	if kind != KindDecisionNeeded {
		if d != nil {
			return nil, fmt.Errorf("decision flags require --kind decision_needed")
		}
		return nil, nil
	}
	if d == nil || strings.TrimSpace(d.Question) == "" || len(d.Options) == 0 && !d.FreeText {
		return nil, ErrDecisionRequired
	}
	question, err := cleanText("question", d.Question, 500, false)
	if err != nil {
		return nil, err
	}
	if len(d.Options) > 9 {
		return nil, fmt.Errorf("at most 9 --option choices are allowed")
	}
	out := &Decision{Question: question, FreeText: true}
	for _, opt := range d.Options {
		label, err := cleanText("option label", opt.Label, 100, false)
		if err != nil {
			return nil, err
		}
		if label == "" {
			return nil, fmt.Errorf("--option needs a nonempty label")
		}
		for _, prev := range out.Options {
			if strings.EqualFold(prev.Label, label) {
				return nil, fmt.Errorf("duplicate --option label %q", label)
			}
		}
		desc, err := cleanText("option description", opt.Description, 300, false)
		if err != nil {
			return nil, err
		}
		out.Options = append(out.Options, Option{Label: label, Description: desc})
		if label == strings.TrimSpace(d.Recommend) {
			out.Recommend = label
		}
	}
	if d.Recommend != "" && out.Recommend == "" {
		return nil, fmt.Errorf("--recommend must match an --option label")
	}
	return out, nil
}
