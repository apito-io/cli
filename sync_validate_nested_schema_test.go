package main

import "testing"

func TestValidateNestedRepeatedSchemaJSON(t *testing.T) {
	const raw = `{"models":[{"name":"exam","fields":[{"identifier":"title","label":"Title","field_type":"text","input_type":"string"},{"identifier":"routine","label":"Routine","field_type":"repeated","input_type":"repeated","sub_field_info":[{"identifier":"class_code","label":"Class Code","field_type":"text","input_type":"string"},{"identifier":"details","label":"Details","field_type":"repeated","input_type":"repeated","sub_field_info":[{"identifier":"date_and_time","label":"Date and Time","field_type":"date","input_type":"string"}]}]}]}]}`
	models, err := parseModelsFromSchemaJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	models = sanitizeBlueprintModels(models)
	if len(models) == 0 {
		t.Fatal("expected models after sanitize")
	}
	if issues := validateSyncModels(models); len(issues) != 0 {
		t.Fatalf("%s", formatSchemaValidationReport(issues))
	}
}
