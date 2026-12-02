package runtime_test

import (
	"os"
	"regexp"
	"strconv"
	"testing"

	"github.com/Wei-Shaw/sub2api/ent/group"
	_ "github.com/Wei-Shaw/sub2api/ent/runtime"
	"github.com/Wei-Shaw/sub2api/ent/schema"
)

func TestGroupRuntimeDescriptorsMatchSchema(t *testing.T) {
	source, err := os.ReadFile("runtime.go")
	if err != nil {
		t.Fatal(err)
	}
	fields := schema.Group{}.Fields()
	bindings := regexp.MustCompile(`// groupDesc\w+ is the schema descriptor for (\w+) field\.\s+groupDesc\w+ := groupFields\[(\d+)\]\.Descriptor\(\)`).FindAllSubmatch(source, -1)
	if len(bindings) == 0 {
		t.Fatal("no Group runtime descriptor bindings found")
	}
	seen := make(map[string]bool, len(bindings))
	for _, binding := range bindings {
		name := string(binding[1])
		index, err := strconv.Atoi(string(binding[2]))
		if err != nil || index >= len(fields) {
			t.Fatalf("invalid descriptor index for %s: %s", name, binding[2])
		}
		descriptor := fields[index].Descriptor()
		if descriptor.Name != name {
			t.Errorf("Group runtime %s uses field %d (%s, %s)", name, index, descriptor.Name, descriptor.Info)
		}
		if seen[name] {
			t.Errorf("duplicate Group runtime binding for %s", name)
		}
		seen[name] = true
	}
	for _, field := range fields {
		descriptor := field.Descriptor()
		if (descriptor.Default != nil || len(descriptor.Validators) > 0) && !seen[descriptor.Name] {
			t.Errorf("missing Group runtime default/validator binding for %s", descriptor.Name)
		}
		if !group.ValidColumn(descriptor.Name) {
			t.Errorf("generated Group columns omit schema field %s", descriptor.Name)
		}
	}
}

func TestGroupGeneratedDefaultsMatchSchemaFieldTypes(t *testing.T) {
	if group.DefaultImageCountBilling {
		t.Fatalf("image_count_billing default = %v, want false", group.DefaultImageCountBilling)
	}
	if group.DefaultProfitMinMargin != 0 {
		t.Fatalf("profit_min_margin default = %v, want 0", group.DefaultProfitMinMargin)
	}
	if group.DefaultProfitSafetyBuffer != 0 {
		t.Fatalf("profit_safety_buffer default = %v, want 0", group.DefaultProfitSafetyBuffer)
	}
	if group.DefaultSubscriptionConcurrency != 0 {
		t.Fatalf("subscription_concurrency default = %v, want 0", group.DefaultSubscriptionConcurrency)
	}
	if group.SubscriptionConcurrencyValidator == nil {
		t.Fatal("subscription_concurrency validator is nil")
	}
	for _, value := range []int{0, 7} {
		if err := group.SubscriptionConcurrencyValidator(value); err != nil {
			t.Fatalf("subscription_concurrency validator rejected %d: %v", value, err)
		}
	}
	if err := group.SubscriptionConcurrencyValidator(-1); err == nil {
		t.Fatal("subscription_concurrency validator accepted negative value")
	}
}
