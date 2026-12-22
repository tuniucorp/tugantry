package litellm

import "testing"

func TestConfigureGoalModel(t *testing.T) {
	c, err := New("https://example.com/v1", "test-admin", "tugantry", []string{"deepseek-flash"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.ConfigureGoalModel("deepseek-flash"); err != nil {
		t.Fatal(err)
	}
	if c.goalModel != "deepseek-flash" {
		t.Fatal("configured model ignored")
	}
	if err := c.ConfigureGoalModel("unknown"); err == nil {
		t.Fatal("unknown model accepted")
	}
	c.models = nil
	if err := c.ConfigureGoalModel("deepseek-flash"); err == nil {
		t.Fatal("disabled model accepted")
	}
}
