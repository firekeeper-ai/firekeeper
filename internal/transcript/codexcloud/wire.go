package codexcloud

import (
	"google.golang.org/protobuf/encoding/protowire"
)

// message is a decoded protobuf message: the values of each field, in order.
// The service publishes no schema, so fields are read by number; NOTES.md
// lists them.
type message map[protowire.Number][]value

type value struct {
	num   uint64
	bytes []byte
}

func decode(b []byte) (message, error) {
	m := message{}
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return nil, errShape
		}
		b = b[n:]
		var v value
		switch typ {
		case protowire.VarintType:
			v.num, n = protowire.ConsumeVarint(b)
		case protowire.BytesType:
			v.bytes, n = protowire.ConsumeBytes(b)
		default:
			n = protowire.ConsumeFieldValue(num, typ, b)
		}
		if n < 0 {
			return nil, errShape
		}
		b = b[n:]
		m[num] = append(m[num], v)
	}
	return m, nil
}

// text returns a string field, or "". The last value wins, as in protobuf.
func (m message) text(n protowire.Number) string {
	if vs := m[n]; len(vs) > 0 {
		return string(vs[len(vs)-1].bytes)
	}
	return ""
}

func (m message) uint(n protowire.Number) (uint64, bool) {
	if vs := m[n]; len(vs) > 0 {
		return vs[len(vs)-1].num, true
	}
	return 0, false
}

func (m message) message(n protowire.Number) (message, bool, error) {
	vs := m[n]
	if len(vs) == 0 {
		return nil, false, nil
	}
	sub, err := decode(vs[len(vs)-1].bytes)
	return sub, err == nil, err
}

func (m message) messages(n protowire.Number) ([]message, error) {
	out := make([]message, 0, len(m[n]))
	for _, v := range m[n] {
		sub, err := decode(v.bytes)
		if err != nil {
			return nil, err
		}
		out = append(out, sub)
	}
	return out, nil
}

func appendString(b []byte, n protowire.Number, s string) []byte {
	return protowire.AppendString(protowire.AppendTag(b, n, protowire.BytesType), s)
}

func appendUint(b []byte, n protowire.Number, v uint64) []byte {
	return protowire.AppendVarint(protowire.AppendTag(b, n, protowire.VarintType), v)
}
