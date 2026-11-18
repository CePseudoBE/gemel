package core

type valueKind uint8

const (
	kindNone valueKind = iota
	kindNumber
	kindText
	kindBool
)

// Value is a property value: a number, a text or a boolean; the zero Value holds nothing.
type Value struct {
	kind    valueKind
	number  float64
	text    string
	boolean bool
}

// NumberValue returns a Value holding f.
func NumberValue(f float64) Value {
	return Value{kind: kindNumber, number: f}
}

// TextValue returns a Value holding s.
func TextValue(s string) Value {
	return Value{kind: kindText, text: s}
}

// BoolValue returns a Value holding b.
func BoolValue(b bool) Value {
	return Value{kind: kindBool, boolean: b}
}

// Number returns the number held by v and whether v holds a number.
func (v Value) Number() (float64, bool) {
	return v.number, v.kind == kindNumber
}

// Text returns the text held by v and whether v holds a text.
func (v Value) Text() (string, bool) {
	return v.text, v.kind == kindText
}

// Bool returns the boolean held by v and whether v holds a boolean.
func (v Value) Bool() (bool, bool) {
	return v.boolean, v.kind == kindBool
}
