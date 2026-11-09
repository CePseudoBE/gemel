package core

// Value is a property value; the zero Value holds nothing.
type Value struct {
	number   float64
	isNumber bool
}

// NumberValue returns a Value holding f.
func NumberValue(f float64) Value {
	return Value{number: f, isNumber: true}
}

// Number returns the number held by v and whether v holds a number.
func (v Value) Number() (float64, bool) {
	return v.number, v.isNumber
}
