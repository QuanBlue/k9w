package ai

import "testing"

func TestModelPrice(t *testing.T) {
	yml := "providers:\n  - id: p1\n    type: anthropic\n    apiKeyFile: /k/ok\n    models: [{id: m1, priceIn: 3, priceOut: 15.5}, {id: m2}]\n"
	cfg, err := ParseConfig([]byte(yml), func(string) string { return "" }, func(string) ([]byte, error) { return []byte("k"), nil })
	if err != nil {
		t.Fatal(err)
	}
	m := cfg.Providers[0].Models[0]
	if m.PriceIn != 3 || m.PriceOut != 15.5 {
		t.Fatalf("%+v", m)
	}
	s := &Service{}
	s.setState(fileState(cfg))
	if in, out, ok := s.ModelPrice("p1/m1"); !ok || in != 3 || out != 15.5 {
		t.Fatalf("%v %v %v", in, out, ok)
	}
	if _, _, ok := s.ModelPrice("p1/m2"); ok {
		t.Fatal("a model without a price has one")
	}
	if _, _, ok := s.ModelPrice("p1/none"); ok {
		t.Fatal("unknown model has a price")
	}
}
