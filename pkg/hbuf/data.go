package hbuf

import (
	"errors"
	"reflect"
)

type Type byte

const (
	TInt = iota + 0
	TUint
	TFloat
	TBool
	TBytes
	TList
	TMap
	TData
)

type Data interface {
	Descriptors() Descriptor
}

var errInvalidData = errors.New("hbuf: data must be a non-nil pointer")

func Marshal(data Data) ([]byte, error) {
	v := reflect.ValueOf(data)
	if v.Kind() != reflect.Pointer || v.IsNil() {
		return nil, errInvalidData
	}
	buf := data.Descriptors().Encode(make([]byte, 0, 128), v.UnsafePointer(), nil)
	if buf == nil {
		return nil, errors.New("hbuf: time outside unsigned 42-bit Unix seconds range")
	}
	return buf, nil
}

func Unmarshal(buf []byte, data Data) error {
	if len(buf) == 0 {
		return nil
	}
	v := reflect.ValueOf(data)
	if v.Kind() != reflect.Pointer || v.IsNil() {
		return errInvalidData
	}
	typ, idLen, valueLen, buf, err := DecodeType(buf)
	if err != nil {
		return err
	}
	if idLen != 1 {
		return errors.New("hbuf: invalid root tag")
	}
	rest, err := data.Descriptors().Decode(buf, v.UnsafePointer(), typ, true, valueLen)
	if err != nil {
		return err
	}
	if len(rest) != 0 {
		return errors.New("hbuf: trailing data")
	}
	return nil
}
