package utils

import (
	"slices"
	"testing"
)

func TestGetJSONKeys(t *testing.T) {
	const jsonStr = `{
		"Name": "test",
		"TableName": "test",
		"TemplateID": "test",
		"TemplateInfo": "test",
		"Limit": 0
	}`
	keys, err := GetJSONKeys(jsonStr)
	if err != nil {
		t.Fatalf("GetJSONKeys: %v", err)
	}
	want := []string{"Name", "TableName", "TemplateID", "TemplateInfo", "Limit"}
	if !slices.Equal(keys, want) {
		t.Errorf("GetJSONKeys = %v, want %v", keys, want)
	}
}
