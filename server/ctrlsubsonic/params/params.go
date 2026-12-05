// package params provides methods on url.Values for parsing params for the subsonic api

// the format of the functions are:
//     `Get[First|Or|FirstOr][Int|ID|Bool|TimeMs][List]`

// first component (key selection):
//     ""        -> lookup the key as usual, err if not found
//     "First"   -> lookup from a list of possible keys, err if none found
//     "Or"      -> lookup the key as usual, return `or` if not found
//     "FirstOr" -> lookup from a list of possible keys, return `or` if not found

// second component (type selection):
//     ""      -> parse the value as a string
//     "Int"   -> parse the value as an integer
//     "Float" -> parse the value as a float
//     "ID"    -> parse the value as an artist, track, album etc id
//     "Bool"  -> parse the value as a boolean

// last component (list parsing with stacked keys, eg. `?a=1&a=2&a=3`):
//     ""     -> return the first value, eg. `1`
//     "List" -> return all values, eg. `{1, 2, 3}`

// note: these bulk of these funcs were generated with vim macros, so let me know if
// you see something wrong :)

package params

import (
	"errors"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"go.senan.xyz/gonic/server/ctrlsubsonic/specid"
)

var ErrNoValues = errors.New("no values provided")

type Params url.Values

func New(r *http.Request) Params {
	// first load params from the url
	params := r.URL.Query()
	// also if there's any in the post body, use those too
	if err := r.ParseForm(); err == nil {
		maps.Copy(params, r.Form)
	}
	return Params(params)
}

func (p Params) get(key string) []string {
	return p[key]
}

func (p Params) getFirst(keys []string) []string {
	for _, k := range keys {
		if v, ok := p[k]; ok {
			return v
		}
	}
	return nil
}

// str {get, get first, get or, get first or}

func (p Params) Get(key string) (string, error) {
	return parse(p.get(key), parseStr)
}

func (p Params) GetFirst(keys ...string) (string, error) {
	return parse(p.getFirst(keys), parseStr)
}

func (p Params) GetOr(key string, or string) string {
	return parseOr(p.get(key), or, parseStr)
}

func (p Params) GetFirstOr(or string, keys ...string) string {
	return parseOr(p.getFirst(keys), or, parseStr)
}

// []str {get, get first, get or, get first or}

func (p Params) GetList(key string) ([]string, error) {
	return parseList(p.get(key), parseStr)
}

func (p Params) GetFirstList(keys ...string) ([]string, error) {
	return parseList(p.getFirst(keys), parseStr)
}

func (p Params) GetOrList(key string, or []string) []string {
	return parseListOr(p.get(key), or, parseStr)
}

func (p Params) GetFirstOrList(or []string, keys ...string) []string {
	return parseListOr(p.getFirst(keys), or, parseStr)
}

// int {get, get first, get or, get first or}

func (p Params) GetInt(key string) (int, error) {
	return parse(p.get(key), parseInt)
}

func (p Params) GetFirstInt(keys ...string) (int, error) {
	return parse(p.getFirst(keys), parseInt)
}

func (p Params) GetOrInt(key string, or int) int {
	return parseOr(p.get(key), or, parseInt)
}

func (p Params) GetFirstOrInt(or int, keys ...string) int {
	return parseOr(p.getFirst(keys), or, parseInt)
}

// []int {get, get first, get or, get first or}

func (p Params) GetIntList(key string) ([]int, error) {
	return parseList(p.get(key), parseInt)
}

func (p Params) GetFirstIntList(keys ...string) ([]int, error) {
	return parseList(p.getFirst(keys), parseInt)
}

func (p Params) GetOrIntList(key string, or []int) []int {
	return parseListOr(p.get(key), or, parseInt)
}

func (p Params) GetFirstOrIntList(or []int, keys ...string) []int {
	return parseListOr(p.getFirst(keys), or, parseInt)
}

// float {get, get first, get or, get first or}

func (p Params) GetFloat(key string) (float64, error) {
	return parse(p.get(key), parseFloat)
}

func (p Params) GetFirstFloat(keys ...string) (float64, error) {
	return parse(p.getFirst(keys), parseFloat)
}

func (p Params) GetOrFloat(key string, or float64) float64 {
	return parseOr(p.get(key), or, parseFloat)
}

func (p Params) GetFirstOrFloat(or float64, keys ...string) float64 {
	return parseOr(p.getFirst(keys), or, parseFloat)
}

// []float {get, get first, get or, get first or}

func (p Params) GetFloatList(key string) ([]float64, error) {
	return parseList(p.get(key), parseFloat)
}

func (p Params) GetFirstFloatList(keys ...string) ([]float64, error) {
	return parseList(p.getFirst(keys), parseFloat)
}

func (p Params) GetOrFloatList(key string, or []float64) []float64 {
	return parseListOr(p.get(key), or, parseFloat)
}

func (p Params) GetFirstOrFloatList(or []float64, keys ...string) []float64 {
	return parseListOr(p.getFirst(keys), or, parseFloat)
}

// specid.ID {get, get first, get or, get first or}

func (p Params) GetID(key string) (specid.ID, error) {
	return parse(p.get(key), parseID)
}

func (p Params) GetFirstID(keys ...string) (specid.ID, error) {
	return parse(p.getFirst(keys), parseID)
}

func (p Params) GetOrID(key string, or specid.ID) specid.ID {
	return parseOr(p.get(key), or, parseID)
}

func (p Params) GetFirstOrID(or specid.ID, keys ...string) specid.ID {
	return parseOr(p.getFirst(keys), or, parseID)
}

// []specid.ID {get, get first, get or, get first or}

func (p Params) GetIDList(key string) ([]specid.ID, error) {
	return parseList(p.get(key), parseID)
}

func (p Params) GetFirstIDList(keys ...string) ([]specid.ID, error) {
	return parseList(p.getFirst(keys), parseID)
}

func (p Params) GetOrIDList(key string, or []specid.ID) []specid.ID {
	return parseListOr(p.get(key), or, parseID)
}

func (p Params) GetFirstOrIDList(or []specid.ID, keys ...string) []specid.ID {
	return parseListOr(p.getFirst(keys), or, parseID)
}

// bool {get, get first, get or, get first or}

func (p Params) GetBool(key string) (bool, error) {
	return parse(p.get(key), parseBool)
}

func (p Params) GetFirstBool(keys ...string) (bool, error) {
	return parse(p.getFirst(keys), parseBool)
}

func (p Params) GetOrBool(key string, or bool) bool {
	return parseOr(p.get(key), or, parseBool)
}

func (p Params) GetFirstOrBool(or bool, keys ...string) bool {
	return parseOr(p.getFirst(keys), or, parseBool)
}

// []bool {get, get first, get or, get first or}

func (p Params) GetBoolList(key string) ([]bool, error) {
	return parseList(p.get(key), parseBool)
}

func (p Params) GetFirstBoolList(keys ...string) ([]bool, error) {
	return parseList(p.getFirst(keys), parseBool)
}

func (p Params) GetOrBoolList(key string, or []bool) []bool {
	return parseListOr(p.get(key), or, parseBool)
}

func (p Params) GetFirstOrBoolList(or []bool, keys ...string) []bool {
	return parseListOr(p.getFirst(keys), or, parseBool)
}

// time {get, get first, get or, get first or}

func (p Params) GetTime(key string) (time.Time, error) {
	return parse(p.get(key), parseTime)
}

func (p Params) GetFirstTime(keys ...string) (time.Time, error) {
	return parse(p.getFirst(keys), parseTime)
}

func (p Params) GetOrTime(key string, or time.Time) time.Time {
	return parseOr(p.get(key), or, parseTime)
}

func (p Params) GetFirstOrTime(or time.Time, keys ...string) time.Time {
	return parseOr(p.getFirst(keys), or, parseTime)
}

func parseStr(in string) (string, error)    { return in, nil }
func parseInt(in string) (int, error)       { return strconv.Atoi(in) }
func parseFloat(in string) (float64, error) { return strconv.ParseFloat(in, 64) }
func parseID(in string) (specid.ID, error)  { return specid.New(in) }
func parseBool(in string) (bool, error)     { return strconv.ParseBool(in) }

func parseTime(in string) (time.Time, error) {
	ms, err := strconv.ParseInt(in, 10, 64)
	if err != nil {
		return time.Time{}, err
	}
	return time.UnixMilli(ms), nil
}

func parse[T any](values []string, parseValue func(string) (T, error)) (T, error) {
	var zero T
	if len(values) == 0 {
		return zero, ErrNoValues
	}
	return parseValue(values[0])
}

func parseList[T any](values []string, parseValue func(string) (T, error)) ([]T, error) {
	if len(values) == 0 {
		return nil, ErrNoValues
	}
	var ret []T
	for _, value := range values {
		parsed, err := parseValue(value)
		if err != nil {
			return ret, err
		}
		ret = append(ret, parsed)
	}
	return ret, nil
}

func parseOr[T any](values []string, or T, parseValue func(string) (T, error)) T {
	ret, err := parse(values, parseValue)
	if err != nil {
		return or
	}
	return ret
}

func parseListOr[T any](values []string, or []T, parseValue func(string) (T, error)) []T {
	ret, err := parseList(values, parseValue)
	if err != nil {
		return or
	}
	return ret
}
