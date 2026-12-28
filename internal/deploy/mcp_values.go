package deploy

import (
	"bytes"
	"encoding/json"
	"math/big"
	"reflect"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
)

func unmarshalJSON(data []byte, out any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if json.Valid(data) && dec.Decode(out) == nil {
		return nil
	}
	return json.Unmarshal(data, out)
}

func sameJSON(a, b any) bool {
	return reflect.DeepEqual(exactValue(a), exactValue(b))
}

func exactValue(val any) any {
	switch v := val.(type) {
	case nil, bool, string, time.Time, toml.LocalDate, toml.LocalDateTime, toml.LocalTime:
		return v
	case json.Number:
		return exactNumber(v)
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = exactValue(item)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[key] = exactValue(item)
		}
		return out
	}
	data, err := json.Marshal(val)
	if err != nil {
		return val
	}
	var out any
	if err := unmarshalJSON(data, &out); err != nil {
		return val
	}
	return exactValue(out)
}

type decimal struct{ digits, exponent string }

func exactNumber(n json.Number) decimal {
	text, negative := strings.CutPrefix(n.String(), "-")
	mantissa, power, hasPower := strings.Cut(strings.ToLower(text), "e")
	whole, fraction, _ := strings.Cut(mantissa, ".")
	digits := strings.TrimLeft(whole+fraction, "0")
	significant := strings.TrimRight(digits, "0")
	if significant == "" {
		return decimal{}
	}
	exponent := new(big.Int)
	if hasPower {
		exponent.SetString(power, 10)
	}
	exponent.Add(exponent, big.NewInt(int64(len(digits)-len(significant)-len(fraction))))
	if negative {
		significant = "-" + significant
	}
	return decimal{significant, exponent.String()}
}
