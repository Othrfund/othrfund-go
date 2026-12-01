package othrfund

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"unicode"
)

// The Go types are written by hand; these tests hold them to
// openapi/openapi.yaml of the developer repository. Outside it (a published
// module) the file is missing and the tests skip.

func loadContract(t *testing.T) (schemas map[string]any, sdkNames []string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "openapi", "openapi.yaml"))
	if os.IsNotExist(err) {
		t.Skip("openapi/openapi.yaml not found")
	}
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(b), "\n")
	for _, l := range lines {
		if name, ok := strings.CutPrefix(strings.TrimSpace(l), "x-sdk: "); ok {
			sdkNames = append(sdkNames, name)
		}
	}
	start := slices.Index(lines, "  schemas:")
	if start < 0 {
		t.Fatal("no components.schemas")
	}
	end := start + 1
	for end < len(lines) && (strings.TrimSpace(lines[end]) == "" || indentOf(lines[end]) > 2) {
		end++
	}
	schemas, _ = parseYAML(lines[start+1 : end]).(map[string]any)
	if len(schemas) < 30 {
		t.Fatalf("read %d schemas", len(schemas))
	}
	return schemas, sdkNames
}

// properties of a schema, following $ref and allOf.
func properties(t *testing.T, schemas map[string]any, s map[string]any) map[string]any {
	t.Helper()
	out := map[string]any{}
	if ref, ok := s["$ref"].(string); ok {
		target, ok := schemas[strings.TrimPrefix(ref, "#/components/schemas/")].(map[string]any)
		if !ok {
			t.Fatalf("unknown $ref %s", ref)
		}
		return properties(t, schemas, target)
	}
	for _, part := range asList(s["allOf"]) {
		for k, v := range properties(t, schemas, part.(map[string]any)) {
			out[k] = v
		}
	}
	if p, ok := s["properties"].(map[string]any); ok {
		for k, v := range p {
			out[k] = v
		}
	}
	return out
}

func asList(v any) []any { l, _ := v.([]any); return l }

// jsonFields are the JSON names of a struct, embedded structs included.
func jsonFields(t reflect.Type) map[string]reflect.StructField {
	out := map[string]reflect.StructField{}
	for i := range t.NumField() {
		f := t.Field(i)
		tag := strings.Split(f.Tag.Get("json"), ",")[0]
		if f.Anonymous && tag == "" {
			for k, v := range jsonFields(f.Type) {
				out[k] = v
			}
			continue
		}
		if tag != "-" && tag != "" {
			out[tag] = f
		}
	}
	return out
}

// checkStruct: the struct has exactly the schema's properties, and nested
// object properties are checked against the nested struct.
func checkStruct(t *testing.T, schemas map[string]any, name string, schema map[string]any, typ reflect.Type) {
	t.Helper()
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	props := properties(t, schemas, schema)
	fields := jsonFields(typ)
	var want, got []string
	for k := range props {
		want = append(want, k)
	}
	for k := range fields {
		got = append(got, k)
	}
	sort.Strings(want)
	sort.Strings(got)
	if !slices.Equal(want, got) {
		t.Errorf("%s (%s): fields %v, contract %v", name, typ.Name(), got, want)
		return
	}
	for k, p := range props {
		ps := p.(map[string]any)
		ft := fields[k].Type
		for ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		if _, nested := ps["properties"]; nested && ft.Kind() == reflect.Struct {
			checkStruct(t, schemas, name+"."+k, ps, ft)
		}
	}
}

func TestTypesMatchContract(t *testing.T) {
	schemas, _ := loadContract(t)
	types := map[string]any{
		"Money": Money{}, "ReferralCompany": ReferralCompany{}, "ReferralContact": ReferralContact{},
		"ReferralFundingNeed": ReferralFundingNeed{}, "ReferralDocument": ReferralDocument{}, "Referral": Referral{},
		"ReferralCreateParams": ReferralCreateParams{}, "SandboxReferralAdvanceParams": SandboxReferralAdvanceParams{},
		"ReferralList": ReferralList{}, "Event": Event{}, "EventList": EventList{}, "EventType": EventType{},
		"EventTypeList": EventTypeList{}, "WebhookEndpoint": WebhookEndpoint{},
		"WebhookEndpointWithSecret": WebhookEndpointWithSecret{}, "WebhookEndpointCreateParams": WebhookEndpointCreateParams{},
		"WebhookEndpointUpdateParams": WebhookEndpointUpdateParams{}, "WebhookEndpointRollSecretParams": WebhookEndpointRollSecretParams{},
		"WebhookEndpointTestParams": WebhookEndpointTestParams{}, "DeletedWebhookEndpoint": DeletedWebhookEndpoint{},
		"WebhookEndpointList": WebhookEndpointList{}, "WebhookDelivery": WebhookDelivery{}, "WebhookAttempt": WebhookAttempt{},
		"WebhookDeliveryWithAttempts": WebhookDeliveryWithAttempts{}, "WebhookDeliveryList": WebhookDeliveryList{},
		"RequestLog": RequestLog{}, "RequestLogDetail": RequestLogDetail{}, "RequestLogList": RequestLogList{}, "Me": Me{},
		"ErrorIssue": ErrorIssue{},
	}
	for name, v := range types {
		s, ok := schemas[name].(map[string]any)
		if !ok {
			t.Errorf("no schema %s", name)
			continue
		}
		checkStruct(t, schemas, name, s, reflect.TypeOf(v))
	}
	// ReferralEventData is the data of every referral.* event: the status
	// events' data and that of referral.document_added together.
	union := properties(t, schemas, schemas["ReferralStatusEventData"].(map[string]any))
	added := properties(t, schemas, asList(schemas["ReferralDocumentAddedEvent"].(map[string]any)["allOf"])[1].(map[string]any))
	for k, v := range properties(t, schemas, added["data"].(map[string]any)) {
		union[k] = v
	}
	checkStruct(t, schemas, "referral event data", map[string]any{"properties": union}, reflect.TypeOf(ReferralEventData{}))
	// The upload params are multipart, not JSON: file and category.
	upload := properties(t, schemas, schemas["ReferralDocumentUploadParams"].(map[string]any))
	if len(upload) != 2 || upload["file"] == nil || upload["category"] == nil {
		t.Errorf("ReferralDocumentUploadParams %v", upload)
	}
}

func TestEnumsMatchContract(t *testing.T) {
	schemas, _ := loadContract(t)
	enums := map[string][]string{
		"ReferralStatusParam": strs(ReferralStatusParamSubmitted, ReferralStatusParamDataCollection, ReferralStatusParamScreening,
			ReferralStatusParamMatched, ReferralStatusParamFundingSecured, ReferralStatusParamPaidOut, ReferralStatusParamDeclined,
			ReferralStatusParamWithdrawn),
		"DeclineReasonParam": strs(DeclineReasonParamNotEligible, DeclineReasonParamInsufficientData, DeclineReasonParamDuplicate,
			DeclineReasonParamOther),
		"DocumentCategory": strs(DocumentCategoryAccounting, DocumentCategoryRevenue, DocumentCategoryBanking, DocumentCategorySales,
			DocumentCategoryLegal, DocumentCategoryOther),
		"EventTypeNameParam": strs(EventTypeNameParamReferralCreated, EventTypeNameParamReferralStatusChanged,
			EventTypeNameParamReferralDocumentAdded, EventTypeNameParamReferralFundingSecured, EventTypeNameParamReferralDeclined,
			EventTypeNameParamReferralWithdrawn),
		"WebhookEndpointStatusParam": strs(WebhookEndpointStatusParamEnabled, WebhookEndpointStatusParamDisabled),
		"WebhookDeliveryStatusParam": strs(WebhookDeliveryStatusParamPending, WebhookDeliveryStatusParamSucceeded,
			WebhookDeliveryStatusParamFailed),
	}
	for name, got := range enums {
		var want []string
		for _, v := range asList(schemas[name].(map[string]any)["enum"]) {
			want = append(want, v.(string))
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: constants %v, contract %v", name, got, want)
		}
	}
}

func strs[T ~string](vs ...T) []string {
	out := make([]string, len(vs))
	for i, v := range vs {
		out[i] = string(v)
	}
	return out
}

// Every x-sdk name is a method: referrals.documents.upload is
// Client.Referrals.Documents.Upload.
func TestEveryOperationHasAMethod(t *testing.T) {
	_, names := loadContract(t)
	if len(names) < 20 {
		t.Fatalf("read %d x-sdk names", len(names))
	}
	c := reflect.ValueOf(New("of_test_x"))
	for _, name := range names {
		v := c
		parts := strings.Split(name, ".")
		for i, part := range parts {
			exported := string(unicode.ToUpper(rune(part[0]))) + part[1:]
			if i == len(parts)-1 {
				v = v.MethodByName(exported)
			} else {
				v = v.Elem().FieldByName(exported)
			}
			if !v.IsValid() {
				t.Errorf("%s: no %s", name, exported)
				break
			}
		}
	}
}

// parseYAML reads the block YAML openapi.yaml is written in: maps, "- "
// lists, scalars, flow lists and block scalars. Enough for the contract,
// not a general parser.
func parseYAML(lines []string) any {
	var ls []yamlLine
	for _, l := range lines {
		trimmed := strings.TrimSpace(l)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			ls = append(ls, yamlLine{indent: -1, text: l})
			continue
		}
		ls = append(ls, yamlLine{indentOf(l), trimmed})
	}
	p := &yamlParser{lines: ls}
	p.skipBlank()
	if p.i >= len(ls) {
		return nil
	}
	return p.block(ls[p.i].indent)
}

type yamlLine struct {
	indent int
	text   string
}

type yamlParser struct {
	lines []yamlLine
	i     int
}

func indentOf(l string) int { return len(l) - len(strings.TrimLeft(l, " ")) }

func (p *yamlParser) skipBlank() {
	for p.i < len(p.lines) && p.lines[p.i].indent < 0 {
		p.i++
	}
}

func (p *yamlParser) block(indent int) any {
	if strings.HasPrefix(p.lines[p.i].text, "- ") || p.lines[p.i].text == "-" {
		return p.list(indent)
	}
	return p.mapping(indent)
}

func (p *yamlParser) list(indent int) []any {
	var out []any
	for p.skipBlank(); p.i < len(p.lines) && p.lines[p.i].indent == indent && strings.HasPrefix(p.lines[p.i].text, "-"); p.skipBlank() {
		rest := strings.TrimSpace(strings.TrimPrefix(p.lines[p.i].text, "-"))
		if rest == "" {
			p.i++
			p.skipBlank()
			out = append(out, p.block(p.lines[p.i].indent))
			continue
		}
		if key, _, isMap := splitKey(rest); isMap && key != "" {
			// "- key: value": a map whose keys sit two columns in.
			p.lines[p.i] = yamlLine{indent + 2, rest}
			out = append(out, p.mapping(indent+2))
			continue
		}
		out = append(out, p.scalar(rest, indent))
	}
	return out
}

func (p *yamlParser) mapping(indent int) map[string]any {
	out := map[string]any{}
	for p.skipBlank(); p.i < len(p.lines) && p.lines[p.i].indent == indent && !strings.HasPrefix(p.lines[p.i].text, "- "); p.skipBlank() {
		key, value, _ := splitKey(p.lines[p.i].text)
		if value != "" {
			out[key] = p.scalar(value, indent)
			continue
		}
		p.i++
		p.skipBlank()
		next := p.i < len(p.lines)
		switch {
		case next && p.lines[p.i].indent > indent:
			out[key] = p.block(p.lines[p.i].indent)
		case next && p.lines[p.i].indent == indent && strings.HasPrefix(p.lines[p.i].text, "- "):
			out[key] = p.list(indent)
		default:
			out[key] = nil
		}
	}
	return out
}

// scalar reads a value that starts on the current line, with any block
// scalar or continuation lines below it.
func (p *yamlParser) scalar(value string, indent int) any {
	p.i++
	var more []string
	for ; p.i < len(p.lines) && (p.lines[p.i].indent < 0 || p.lines[p.i].indent > indent); p.i++ {
		more = append(more, strings.TrimSpace(p.lines[p.i].text))
	}
	switch {
	case strings.HasPrefix(value, "|") || strings.HasPrefix(value, ">"):
		return strings.Join(more, "\n")
	case strings.HasPrefix(value, "[") && strings.HasSuffix(value, "]"):
		var items []any
		for _, item := range strings.Split(strings.Trim(value, "[]"), ",") {
			if item = strings.TrimSpace(item); item != "" {
				items = append(items, unquote(item))
			}
		}
		return items
	}
	return unquote(strings.Join(append([]string{value}, more...), " "))
}

// splitKey splits "key: value" or "key:"; isMap is false for a plain scalar.
func splitKey(s string) (key, value string, isMap bool) {
	if strings.HasPrefix(s, `"`) || strings.HasPrefix(s, `'`) {
		end := strings.Index(s[1:], s[:1])
		if end < 0 || !strings.HasPrefix(s[end+2:], ":") {
			return "", "", false
		}
		return s[1 : end+1], strings.TrimSpace(s[end+3:]), true
	}
	if k, v, ok := strings.Cut(s, ": "); ok {
		return k, strings.TrimSpace(v), true
	}
	if k, ok := strings.CutSuffix(s, ":"); ok {
		return k, "", true
	}
	return "", "", false
}

func unquote(s string) string {
	if len(s) >= 2 && (s[0] == '"' || s[0] == '\'') && s[len(s)-1] == s[0] {
		return s[1 : len(s)-1]
	}
	return s
}
