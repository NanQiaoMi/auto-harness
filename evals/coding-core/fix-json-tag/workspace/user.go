package user

import "encoding/json"

type User struct {
	Name string `json:"nmae"`
	Age  int    `json:"age"`
}

func Marshal(u User) ([]byte, error) {
	return json.Marshal(u)
}
