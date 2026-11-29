package user

import "testing"

func TestMarshalUsesNameKey(t *testing.T) {
	data, err := Marshal(User{Name: "Ada", Age: 36})
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"name":"Ada","age":36}`
	if string(data) != want {
		t.Fatalf("Marshal = %s, want %s", data, want)
	}
}
