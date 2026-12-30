package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
)

// TemplateType selects which of Tenable.io's lists of Tenable-provided
// templates to read.
//
// The same template -- "advanced", say -- is listed under more than one type,
// and nothing in the docs promises its uuid is the same in each. The docs do
// say which list each consumer draws from: a scan is created from a uuid in the
// scan list, a policy (a user-defined scan template) from one in the policy
// list. Keep the two apart rather than assume they coincide.
type TemplateType string

const (
	TemplateTypeScan   TemplateType = "scan"
	TemplateTypePolicy TemplateType = "policy"
)

// Template is one entry of GET /editor/{type}/templates.
type Template struct {
	UUID  string `json:"uuid"`
	Name  string `json:"name"`
	Title string `json:"title"`
	// The response calls it desc; it is the template's description.
	Description      string `json:"desc"`
	Order            *int   `json:"order"`
	Unsupported      bool   `json:"unsupported"`
	CloudOnly        bool   `json:"cloud_only"`
	SubscriptionOnly bool   `json:"subscription_only"`
	ManagerOnly      bool   `json:"manager_only"`
	// IsAgent and IsWAS are documented as "boolean or null", and the documented
	// example reports null for a template that is not an agent template. They
	// stay pointers so that null is not mistaken for an answer the API gave.
	IsAgent *bool `json:"is_agent"`
	IsWAS   *bool `json:"is_was"`
}

type TemplatesListResponse struct {
	Templates []Template `json:"templates"`
}

func (c *Client) ListTemplates(ctx context.Context, templateType TemplateType) (*TemplatesListResponse, error) {
	var resp TemplatesListResponse
	if err := c.Get(ctx, fmt.Sprintf("/editor/%s/templates", templateType), &resp); err != nil {
		return nil, fmt.Errorf("listing %s templates: %w", templateType, err)
	}
	return &resp, nil
}

// EditorSettings are the values of an editor form, by API key.
//
// GET /editor/scan/{id} is the only response that reports the settings a scan
// is configured with, and it reports them as the form the UI draws: inputs
// nested in groups, sections and the options of other inputs. Each input has an
// id, which is the setting's API key, and a default, which is the value stored
// in the scan. For a template it is the value the template starts from.
type EditorSettings struct {
	// Values holds the scalar values in string form. An input with a null
	// default is left out: the form does not say whether it is empty or was
	// never reported.
	Values map[string]string
	// Lists holds the values of the multiple-choice inputs.
	Lists map[string][]string
}

// Setting returns a reported value, or nil when the form does not carry it.
func (s *EditorSettings) Setting(key string) *string {
	value, ok := s.Values[key]
	if !ok {
		return nil
	}
	return &value
}

// editorForm is the part of GET /editor/{type}/{id} and
// GET /editor/{type}/templates/{uuid} that describes settings.
type editorForm struct {
	Settings any `json:"settings"`
}

// UnmarshalJSON keeps numbers in decimal form rather than as float64.
func (f *editorForm) UnmarshalJSON(data []byte) error {
	var raw struct {
		Settings json.RawMessage `json:"settings"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if len(raw.Settings) == 0 {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw.Settings))
	decoder.UseNumber()
	return decoder.Decode(&f.Settings)
}

// GetScanConfig reads the settings a scan is configured with. Inputs that belong
// to an option that is not selected are left out: they have no effect, and the
// same key can appear under several options with different values.
func (c *Client) GetScanConfig(ctx context.Context, scanID int) (*EditorSettings, error) {
	var form editorForm
	if err := c.Get(ctx, fmt.Sprintf("/editor/scan/%d", scanID), &form); err != nil {
		return nil, fmt.Errorf("getting scan configuration: %w", err)
	}
	settings := newEditorSettings()
	settings.collect(form.Settings, false)
	return settings, nil
}

// GetTemplateDefaults reads the values a Tenable-provided template starts from.
// Inputs under an option that is not selected are included, because a scan may
// have selected it; the selected option wins where a key appears twice.
func (c *Client) GetTemplateDefaults(ctx context.Context, templateType TemplateType, uuid string) (*EditorSettings, error) {
	var form editorForm
	if err := c.Get(ctx, fmt.Sprintf("/editor/%s/templates/%s", templateType, uuid), &form); err != nil {
		return nil, fmt.Errorf("getting %s template: %w", templateType, err)
	}
	settings := newEditorSettings()
	settings.collect(form.Settings, false)
	settings.collect(form.Settings, true)
	return settings, nil
}

func newEditorSettings() *EditorSettings {
	return &EditorSettings{Values: map[string]string{}, Lists: map[string][]string{}}
}

// collect walks a form. A key already collected is never overwritten.
func (s *EditorSettings) collect(node any, unselected bool) {
	switch n := node.(type) {
	case []any:
		for _, item := range n {
			s.collect(item, unselected)
		}
	case map[string]any:
		if inputs, ok := n["inputs"].([]any); ok {
			for _, input := range inputs {
				if input, ok := input.(map[string]any); ok {
					s.collectInput(input, unselected)
				}
			}
		}
		for key, child := range n {
			if key != "inputs" && key != "options" {
				s.collect(child, unselected)
			}
		}
	}
}

func (s *EditorSettings) collectInput(input map[string]any, unselected bool) {
	value, scalar := scalarText(input["default"])
	if id, ok := input["id"].(string); ok && id != "" {
		s.add(id, value, scalar, input["default"])
	}
	// Whatever is nested in the input itself always applies.
	s.collect(input, unselected)

	options, _ := input["options"].([]any)
	for _, option := range options {
		option, ok := option.(map[string]any)
		if !ok {
			continue
		}
		if unselected || scalar && optionIs(option, value) {
			s.collect(option, unselected)
		}
	}
}

func (s *EditorSettings) add(id, value string, scalar bool, raw any) {
	if scalar {
		if _, seen := s.Values[id]; !seen {
			s.Values[id] = value
		}
		return
	}
	items, ok := raw.([]any)
	if _, seen := s.Lists[id]; !ok || seen {
		return
	}
	list := make([]string, 0, len(items))
	for _, item := range items {
		text, ok := scalarText(item)
		if !ok {
			return
		}
		list = append(list, text)
	}
	s.Lists[id] = list
}

// optionIs reports whether an option is the one a value selects. Options are
// named by any of three keys, depending on the input.
func optionIs(option map[string]any, value string) bool {
	for _, key := range []string{"value", "id", "name"} {
		if text, ok := scalarText(option[key]); ok && text == value {
			return true
		}
	}
	return false
}

func scalarText(value any) (string, bool) {
	switch v := value.(type) {
	case string:
		return v, true
	case json.Number:
		return v.String(), true
	case bool:
		return strconv.FormatBool(v), true
	default:
		return "", false
	}
}
