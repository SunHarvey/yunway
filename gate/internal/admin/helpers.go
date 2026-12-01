package admin

import (
	"encoding/json"

	"yunway/gate/internal/ids"
)

func newID() string { return ids.New() }

func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }
