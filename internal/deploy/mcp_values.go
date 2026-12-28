package deploy

import (
	"bytes"
	"encoding/json"
	"math"
	"math/big"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
)

const maxFloatDigits = 766

func unmarshalJSON(data []byte, out any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if json.Valid(data) && dec.Decode(out) == nil {
		return nil
	}
	return json.Unmarshal(data, out)
}

func sameValue(a, b any, isTOML bool) bool {
	return reflect.DeepEqual(exactValue(a, isTOML), exactValue(b, isTOML))
}

func exactValue(val any, isTOML bool) any {
	switch v := val.(type) {
	case nil, bool, string, time.Time, toml.LocalDate, toml.LocalDateTime, toml.LocalTime:
		return v
	case json.Number:
		if f, err := v.Float64(); isTOML && err == nil && strings.ContainsAny(v.String(), ".eE") {
			return exactFloat(f)
		}
		return exactNumber(v)
	case float64:
		if isTOML && !math.IsInf(v, 0) && !math.IsNaN(v) {
			return exactFloat(v)
		}
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = exactValue(item, isTOML)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[key] = exactValue(item, isTOML)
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
	return exactValue(out, isTOML)
}

type decimal struct{ digits, exponent string }

func exactFloat(f float64) decimal {
	return exactNumber(json.Number(strconv.FormatFloat(f, 'e', maxFloatDigits, 64)))
}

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
