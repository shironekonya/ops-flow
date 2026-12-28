package prometheus

import (
	"bytes"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"text/template"
)

// Built-in PromQL template names.
const (
	TemplateUp              = "up"
	TemplateHTTPErrorRate   = "http_error_rate"
	TemplateContainerCPU    = "container_cpu_usage"
	TemplateContainerMemory = "container_memory_usage"
)

// Template describes a reusable PromQL expression.
type Template struct {
	Name        string
	Description string
	PromQL      string
	Vars        []string
}

var labelNameRe = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

var templateDefs = []Template{
	{
		Name:        TemplateUp,
		Description: "Instance availability (up), with optional label filters",
		PromQL:      `up{{selector .}}`,
		Vars:        []string{"job", "namespace", "pod", "instance"},
	},
	{
		Name:        TemplateHTTPErrorRate,
		Description: "HTTP 5xx error ratio over the last 5 minutes",
		PromQL:      `sum(rate(http_requests_total{status=~"5.."{{extraMatchers .}}}[5m])) / clamp_min(sum(rate(http_requests_total{{selector .}}[5m])), 1e-9)`,
		Vars:        []string{"job", "namespace", "pod", "service"},
	},
	{
		Name:        TemplateContainerCPU,
		Description: "Total container CPU usage rate over the last 5 minutes",
		PromQL:      `sum(rate(container_cpu_usage_seconds_total{{selector .}}[5m]))`,
		Vars:        []string{"namespace", "pod", "container", "deployment"},
	},
	{
		Name:        TemplateContainerMemory,
		Description: "Total container working set memory in MiB",
		PromQL:      `sum(container_memory_working_set_bytes{{selector .}}) / 1048576`,
		Vars:        []string{"namespace", "pod", "container", "deployment"},
	},
}

var templatesByName = func() map[string]Template {
	out := make(map[string]Template, len(templateDefs))
	for _, def := range templateDefs {
		out[def.Name] = def
	}
	return out
}()

// Templates returns the built-in template definitions.
func Templates() []Template {
	out := make([]Template, len(templateDefs))
	copy(out, templateDefs)
	return out
}

var templateFuncs = template.FuncMap{
	"selector":      func(filters map[string]string) string { return matchers(filters, false) },
	"extraMatchers": func(filters map[string]string) string { return matchers(filters, true) },
}

// Render renders a named template with label filters as template_vars. Label
// names are validated and values are escaped to prevent PromQL injection.
func Render(name string, vars map[string]string) (string, error) {
	def, ok := templatesByName[name]
	if !ok {
		return "", fmt.Errorf("unknown promql template %q", name)
	}
	if vars == nil {
		vars = map[string]string{}
	}
	for key := range vars {
		if !labelNameRe.MatchString(key) {
			return "", fmt.Errorf("invalid label name %q in template_vars", key)
		}
	}
	parsed, err := template.New(name).Funcs(templateFuncs).Option("missingkey=zero").Parse(def.PromQL)
	if err != nil {
		return "", fmt.Errorf("parse promql template %q: %w", name, err)
	}
	var buf bytes.Buffer
	if err := parsed.Execute(&buf, vars); err != nil {
		return "", fmt.Errorf("render promql template %q: %w", name, err)
	}
	return buf.String(), nil
}

func matchers(filters map[string]string, prefixed bool) string {
	if len(filters) == 0 {
		return ""
	}
	keys := make([]string, 0, len(filters))
	for key := range filters {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		value := filters[key]
		if value == "" {
			continue
		}
		parts = append(parts, fmt.Sprintf(`%s="%s"`, key, escapeLabelValue(value)))
	}
	if len(parts) == 0 {
		return ""
	}
	if prefixed {
		return "," + strings.Join(parts, ",")
	}
	return "{" + strings.Join(parts, ",") + "}"
}

func escapeLabelValue(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, `"`, `\"`)
	value = strings.ReplaceAll(value, "\n", `\n`)
	return value
}
