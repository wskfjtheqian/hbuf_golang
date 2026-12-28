package hbuf

import (
	"encoding/binary"
	"errors"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/shopspring/decimal"
)

// ===================== SkipValue =====================

// SkipValue 根据类型和 valueLen 跳过一段 value。
// 调用约定：只有当 value 确实存在时才调用（即 idLen > 0）。
func SkipValue(buf []byte, typ Type, valueLen uint8) ([]byte, error) {
	switch typ {
	case TInt, TUint, TFloat:
		if len(buf) < int(valueLen) {
			return buf, ErrShortBuffer
		}
		return buf[valueLen:], nil
	case TBool:
		return buf, nil
	case TBytes:
		size, rest, err := DecodeUint64(buf, valueLen)
		if err != nil {
			return buf, err
		}
		if uint64(len(rest)) < size {
			return buf, ErrShortBuffer
		}
		return rest[size:], nil
	case TList, TMap:
		tags := 1
		if typ == TMap {
			tags = 2
		}
		count, rest, err := decodeCollectionCount(buf, valueLen, tags)
		if err != nil {
			return buf, err
		}
		// 数量已按剩余字节校验，乘以每项的 TAG 数不会溢出。
		for range int(count) * tags {
			elemType, flag, width, r, err := decodeElementTag(rest)
			if err != nil {
				return buf, err
			}
			rest = r
			if flag == 1 {
				rest, err = SkipValue(rest, elemType, width)
				if err != nil {
					return buf, err
				}
			}
		}
		return rest, nil
	case TData:
		return decodeDataBody(buf, valueLen, nil, nil, nil)
	}
	return buf, errors.New("hbuf: unknown type")
}

// ===================== Descriptor 接口 =====================

type Descriptor interface {
	IsEmpty(p unsafe.Pointer) bool
	GetValue(p unsafe.Pointer) unsafe.Pointer
	SetValue(p unsafe.Pointer) unsafe.Pointer
	Encode(buf []byte, p unsafe.Pointer, id *uint16) []byte
	Decode(buf []byte, p unsafe.Pointer, typ Type, valRead bool, valueLen uint8) ([]byte, error)
}

// ===================== RefDescriptor =====================

func NewRefDescriptor(d Data, offset uintptr, isPtr bool) Descriptor {
	return &RefDescriptor{
		offset: offset,
		isPtr:  isPtr,
		data:   d,
	}
}

type RefDescriptor struct {
	DataDescriptor
	data Data
	once sync.Once
}

// WithOffset 绑定宿主偏移（tag 反射构建用）。
func (r *RefDescriptor) WithOffset(offset uintptr) Descriptor {
	r.DataDescriptor.offset = offset
	return r
}

func (r *RefDescriptor) IsEmpty(p unsafe.Pointer) bool {
	r.do()
	return r.DataDescriptor.IsEmpty(p)
}

func (r *RefDescriptor) GetValue(p unsafe.Pointer) unsafe.Pointer {
	r.do()
	return r.DataDescriptor.GetValue(p)
}

func (r *RefDescriptor) SetValue(p unsafe.Pointer) unsafe.Pointer {
	r.do()
	return r.DataDescriptor.SetValue(p)
}

func (r *RefDescriptor) Encode(buf []byte, p unsafe.Pointer, id *uint16) []byte {
	r.do()
	return r.DataDescriptor.Encode(buf, p, id)
}

func (r *RefDescriptor) Decode(buf []byte, p unsafe.Pointer, typ Type, valRead bool, valueLen uint8) ([]byte, error) {
	r.do()
	return r.DataDescriptor.Decode(buf, p, typ, valRead, valueLen)
}

func (r *RefDescriptor) do() {
	r.once.Do(func() {
		var desc = r.data.Descriptors().(*DataDescriptor)
		r.fieldMap = desc.fieldMap
		r.fields = desc.fields
		r.fieldIds = desc.fieldIds
		r.typ = desc.typ
		r.extendMap = desc.extendMap
		r.extends = desc.extends
		r.extendIds = desc.extendIds
	})
}

// ===================== DataDescriptor =====================

func NewDataDescriptor(offset uintptr, isPtr bool, typ reflect.Type, extendMap map[uint16]Descriptor, fieldMap map[uint16]Descriptor) Descriptor {
	var extends []Descriptor
	extendIds := make([]uint16, 0, len(extendMap))
	for id := range extendMap {
		extendIds = append(extendIds, id)
	}
	slices.Sort(extendIds)
	for _, id := range extendIds {
		extends = append(extends, extendMap[id])
	}

	var fields []Descriptor
	fieldIds := make([]uint16, 0, len(fieldMap))
	for id := range fieldMap {
		fieldIds = append(fieldIds, id)
	}
	slices.Sort(fieldIds)
	for _, id := range fieldIds {
		fields = append(fields, fieldMap[id])
	}
	return &DataDescriptor{
		offset:    offset,
		fieldMap:  fieldMap,
		fields:    fields,
		fieldIds:  fieldIds,
		extendMap: extendMap,
		extends:   extends,
		extendIds: extendIds,
		isPtr:     isPtr,
		typ:       typ,
	}
}

type DataDescriptor struct {
	offset    uintptr
	fieldMap  map[uint16]Descriptor
	fields    []Descriptor
	fieldIds  []uint16
	isPtr     bool
	typ       reflect.Type
	extendMap map[uint16]Descriptor
	extends   []Descriptor
	extendIds []uint16
}

// WithOffset 绑定宿主偏移（tag 反射构建用）。
func (d *DataDescriptor) WithOffset(offset uintptr) Descriptor {
	d.offset = offset
	return d
}

func (d *DataDescriptor) IsEmpty(p unsafe.Pointer) bool {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return true
		}
	}
	return ptr == nil
}

func (d *DataDescriptor) GetValue(p unsafe.Pointer) unsafe.Pointer {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return nil
		}
	}
	return ptr
}

func (d *DataDescriptor) SetValue(p unsafe.Pointer) unsafe.Pointer {
	if p != nil {
		return unsafe.Add(p, d.offset)
	}
	return nil
}

func (d *DataDescriptor) Encode(buf []byte, p unsafe.Pointer, id *uint16) []byte {
	if p == nil {
		if id == nil && d.isPtr {
			return WriterType(buf, TData, 0, 1)
		}
		return buf
	}
	count := fieldCount(d.fields, p)
	if id == nil {
		buf = WriterType(buf, TData, 1, LengthUint(count))
	} else {
		buf = WriterType(buf, TData, LengthId(*id), LengthUint(count))
		buf = WriterId(buf, *id)
	}
	buf = encodeFields(buf, p, count, d.fields, d.fieldIds)
	if buf == nil {
		return nil
	}
	count = fieldCount(d.extends, p)
	if count == 0 {
		return WriterType(buf, TInt, 0, 1)
	}
	buf = WriterType(buf, TInt, 1, LengthUint(count))
	return encodeFields(buf, p, count, d.extends, d.extendIds)
}

// 普通字段与扩展字段只统计实际写入的值，空指针不占用字段计数。
func fieldCount(fields []Descriptor, p unsafe.Pointer) uint64 {
	var count uint64
	for _, field := range fields {
		if !field.IsEmpty(p) {
			count++
		}
	}
	return count
}

func encodeFields(buf []byte, p unsafe.Pointer, count uint64, fields []Descriptor, ids []uint16) []byte {
	buf = EncodeUint64(buf, count)
	for i, field := range fields {
		buf = field.Encode(buf, field.GetValue(p), &ids[i])
		if buf == nil {
			return nil
		}
	}
	return buf
}

func (d *DataDescriptor) Decode(buf []byte, p unsafe.Pointer, typ Type, valRead bool, valueLen uint8) ([]byte, error) {
	if typ != TData {
		return nil, errors.New("invalid data type")
	}
	if !valRead {
		return buf, nil
	}
	if p != nil && d.isPtr {
		ptr := reflect.New(d.typ.Elem()).UnsafePointer()
		rest, err := decodeDataBody(buf, valueLen, ptr, d.fieldMap, d.extendMap)
		if err == nil {
			*(*unsafe.Pointer)(p) = ptr
		}
		return rest, err
	}
	return decodeDataBody(buf, valueLen, p, d.fieldMap, d.extendMap)
}

// 跳过未知结构时传入空字段表，普通字段和扩展块仍按相同规则检查边界。
func decodeDataBody(buf []byte, width uint8, p unsafe.Pointer, fields, extensions map[uint16]Descriptor) ([]byte, error) {
	buf, err := decodeFields(buf, width, p, fields)
	if err != nil {
		return buf, err
	}
	hasExt, width, buf, err := decodeExtension(buf)
	if err != nil || !hasExt {
		return buf, err
	}
	return decodeFields(buf, width, p, extensions)
}

func decodeFields(buf []byte, width uint8, p unsafe.Pointer, fields map[uint16]Descriptor) ([]byte, error) {
	count, buf, err := DecodeUint64(buf, width)
	if err != nil {
		return buf, err
	}
	for range count {
		typ, idLen, valueLen, rest, err := DecodeType(buf)
		if err != nil {
			return buf, err
		}
		if idLen == 0 {
			return buf, errors.New("hbuf: missing field ID")
		}
		id, rest, err := DecodeId(rest, idLen)
		if err != nil {
			return buf, err
		}
		if field, ok := fields[id]; ok {
			buf, err = field.Decode(rest, field.SetValue(p), typ, true, valueLen)
		} else {
			buf, err = SkipValue(rest, typ, valueLen)
		}
		if err != nil {
			return buf, err
		}
	}
	return buf, nil
}

// ===================== ListDescriptor =====================

func NewListDescriptor[T any](offset uintptr, desc Descriptor, isPtr bool) Descriptor {
	return &ListDescriptor[T]{
		offset: offset,
		desc:   desc,
		isPtr:  isPtr,
	}
}

type ListDescriptor[T any] struct {
	offset uintptr
	desc   Descriptor
	isPtr  bool
}

func (d *ListDescriptor[T]) IsEmpty(p unsafe.Pointer) bool {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return true
		}
	}
	if ptr == nil {
		return true
	} else if len(*(*[]T)(ptr)) == 0 {
		return !d.isPtr
	}
	return false
}

func (d *ListDescriptor[T]) GetValue(p unsafe.Pointer) unsafe.Pointer {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return nil
		}
	}
	return ptr
}

func (d *ListDescriptor[T]) SetValue(p unsafe.Pointer) unsafe.Pointer {
	if p != nil {
		return unsafe.Add(p, d.offset)
	}
	return nil
}

func (d *ListDescriptor[T]) Encode(buf []byte, p unsafe.Pointer, id *uint16) []byte {
	var val []T
	if id != nil {
		if (d.isPtr && p == nil) || (!d.isPtr && (p == nil || len(*(*[]T)(p)) == 0)) {
			return buf
		}

		val = *(*[]T)(p)
		buf = WriterType(buf, TList, LengthId(*id), LengthUint(uint64(len(val))))
		buf = WriterId(buf, *id)
	} else {
		if p == nil {
			if !d.isPtr {
				return buf
			}
			return WriterType(buf, TList, 0, 1)
		}
		val = *(*[]T)(p)
		if len(val) == 0 {
			return WriterType(buf, TList, 0, 1)
		}
		buf = WriterType(buf, TList, 1, LengthUint(uint64(len(val))))
	}

	buf = EncodeUint64(buf, uint64(len(val)))

	for i := 0; i < len(val); i++ {
		buf = d.desc.Encode(buf, d.desc.GetValue(unsafe.Pointer(&val[i])), nil)
		if buf == nil {
			return nil
		}
	}
	return buf
}

func (d *ListDescriptor[T]) Decode(buf []byte, p unsafe.Pointer, typ Type, valRead bool, valueLen uint8) ([]byte, error) {
	if typ != TList {
		return nil, errors.New("invalid list type")
	}
	var count uint64
	var err error
	var idLen uint8

	if valRead {
		count, buf, err = decodeCollectionCount(buf, valueLen, 1)
		if err != nil {
			return buf, err
		}
	}
	if count == 0 {
		return buf, nil
	}
	if p != nil {
		list := make([]T, count)
		for i := uint64(0); i < count; i++ {
			typ, idLen, valueLen, buf, err = decodeElementTag(buf)
			if err != nil {
				return buf, err
			}
			if idLen > 0 {
				buf, err = d.desc.Decode(buf, d.desc.SetValue(unsafe.Pointer(&list[i])), typ, idLen == 1, valueLen)
				if err != nil {
					return buf, err
				}
			}
		}
		if d.isPtr {
			*(*unsafe.Pointer)(p) = unsafe.Pointer(&list)
		} else {
			*(*[]T)(p) = list
		}
	} else {
		for i := uint64(0); i < count; i++ {
			typ, idLen, valueLen, buf, err = decodeElementTag(buf)
			if err != nil {
				return buf, err
			}
			if idLen > 0 {
				buf, err = d.desc.Decode(buf, nil, typ, idLen == 1, valueLen)
				if err != nil {
					return buf, err
				}
			}
		}
	}
	return buf, nil
}

// ===================== MapDescriptor =====================

func NewMapDescriptor[K comparable, V any](offset uintptr, keyDesc Descriptor, valueDesc Descriptor, isPtr bool) Descriptor {
	return &MapDescriptor[K, V]{
		offset:    offset,
		keyDesc:   keyDesc,
		valueDesc: valueDesc,
		isPtr:     isPtr,
	}
}

type MapDescriptor[K comparable, V any] struct {
	offset    uintptr
	keyDesc   Descriptor
	valueDesc Descriptor
	isPtr     bool
}

func (d *MapDescriptor[K, V]) IsEmpty(p unsafe.Pointer) bool {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return true
		}
	}
	if ptr == nil {
		return true
	} else if len(*(*map[K]V)(ptr)) == 0 {
		return !d.isPtr
	}
	return false
}

func (d *MapDescriptor[K, V]) GetValue(p unsafe.Pointer) unsafe.Pointer {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return nil
		}
	}
	return ptr
}

func (d *MapDescriptor[K, V]) SetValue(p unsafe.Pointer) unsafe.Pointer {
	if p != nil {
		return unsafe.Add(p, d.offset)
	}
	return nil
}

func (d *MapDescriptor[K, V]) Encode(buf []byte, p unsafe.Pointer, id *uint16) []byte {
	var val map[K]V
	if id != nil {
		if (d.isPtr && p == nil) || (!d.isPtr && (p == nil || len(*(*map[K]V)(p)) == 0)) {
			return buf
		}

		val = *(*map[K]V)(p)
		buf = WriterType(buf, TMap, LengthId(*id), LengthUint(uint64(len(val))))
		buf = WriterId(buf, *id)
	} else {
		if p == nil {
			if !d.isPtr {
				return buf
			}
			return WriterType(buf, TMap, 0, 1)
		}
		val = *(*map[K]V)(p)
		if len(val) == 0 {
			return WriterType(buf, TMap, 0, 1)
		}
		buf = WriterType(buf, TMap, 1, LengthUint(uint64(len(val))))
	}

	buf = EncodeUint64(buf, uint64(len(val)))

	for k, v := range val {
		buf = d.keyDesc.Encode(buf, d.keyDesc.GetValue(unsafe.Pointer(&k)), nil)
		if buf == nil {
			return nil
		}
		buf = d.valueDesc.Encode(buf, d.valueDesc.GetValue(unsafe.Pointer(&v)), nil)
		if buf == nil {
			return nil
		}
	}
	return buf
}

func (d *MapDescriptor[K, V]) Decode(buf []byte, p unsafe.Pointer, typ Type, valRead bool, valueLen uint8) ([]byte, error) {
	if typ != TMap {
		return nil, errors.New("invalid map type")
	}

	var count uint64
	var err error
	var idLen uint8

	if valRead {
		count, buf, err = decodeCollectionCount(buf, valueLen, 2)
		if err != nil {
			return buf, err
		}
	}
	if count == 0 {
		return buf, nil
	}
	if p != nil {
		m := make(map[K]V, count)
		for i := uint64(0); i < count; i++ {
			var k K
			var v V
			typ, idLen, valueLen, buf, err = decodeElementTag(buf)
			if err != nil {
				return buf, err
			}
			if idLen > 0 {
				buf, err = d.keyDesc.Decode(buf, d.keyDesc.SetValue(unsafe.Pointer(&k)), typ, idLen == 1, valueLen)
				if err != nil {
					return buf, err
				}
			}
			typ, idLen, valueLen, buf, err = decodeElementTag(buf)
			if err != nil {
				return buf, err
			}
			if idLen > 0 {
				buf, err = d.valueDesc.Decode(buf, d.valueDesc.SetValue(unsafe.Pointer(&v)), typ, idLen == 1, valueLen)
				if err != nil {
					return buf, err
				}
			}
			m[k] = v
		}
		if d.isPtr {
			*(*unsafe.Pointer)(p) = unsafe.Pointer(&m)
		} else {
			*(*map[K]V)(p) = m
		}
	} else {
		for i := uint64(0); i < count; i++ {
			typ, idLen, valueLen, buf, err = decodeElementTag(buf)
			if err != nil {
				return buf, err
			}
			if idLen > 0 {
				buf, err = d.keyDesc.Decode(buf, nil, typ, idLen == 1, valueLen)
				if err != nil {
					return buf, err
				}
			}
			typ, idLen, valueLen, buf, err = decodeElementTag(buf)
			if err != nil {
				return buf, err
			}
			if idLen > 0 {
				buf, err = d.valueDesc.Decode(buf, nil, typ, idLen == 1, valueLen)
				if err != nil {
					return buf, err
				}
			}
		}
	}
	return buf, nil
}

// ===================== StringDescriptor =====================

func NewStringDescriptor(offset uintptr, isPtr bool) Descriptor {
	return &StringDescriptor{
		offset: offset,
		isPtr:  isPtr,
	}
}

type StringDescriptor struct {
	offset uintptr
	isPtr  bool
}

// WithOffset 绑定宿主偏移（tag 反射构建用）。
func (d *StringDescriptor) WithOffset(offset uintptr) Descriptor {
	d.offset = offset
	return d
}

func (d *StringDescriptor) IsEmpty(p unsafe.Pointer) bool {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return true
		}
	}
	if ptr == nil {
		return true
	} else if len(*(*string)(ptr)) == 0 {
		return !d.isPtr
	}
	return false
}

func (d *StringDescriptor) GetValue(p unsafe.Pointer) unsafe.Pointer {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return nil
		}
	}
	return ptr
}

func (d *StringDescriptor) SetValue(p unsafe.Pointer) unsafe.Pointer {
	if p != nil {
		return unsafe.Add(p, d.offset)
	}
	return nil
}

func (d *StringDescriptor) Encode(buf []byte, p unsafe.Pointer, id *uint16) []byte {
	var val string
	if id != nil {
		if (d.isPtr && p == nil) || (!d.isPtr && (p == nil || len(*(*string)(p)) == 0)) {
			return buf
		}

		val = *(*string)(p)
		buf = WriterType(buf, TBytes, LengthId(*id), LengthUint(uint64(len(val))))
		buf = WriterId(buf, *id)
	} else {
		if p == nil {
			if !d.isPtr {
				return buf
			}
			return WriterType(buf, TBytes, 0, 1)
		}

		val = *(*string)(p)
		if len(val) == 0 {
			return WriterType(buf, TBytes, 0, 1)
		}
		buf = WriterType(buf, TBytes, 1, LengthUint(uint64(len(val))))
	}
	buf = EncodeUint64(buf, uint64(len(val)))
	return append(buf, val...)
}

func (d *StringDescriptor) Decode(buf []byte, p unsafe.Pointer, typ Type, valRead bool, valueLen uint8) ([]byte, error) {
	var val string
	var err error
	switch typ {
	case TBool:
		if 2 == valueLen {
			val = "true"
		} else {
			val = "false"
		}
	case TInt:
		if valRead {
			var temp int64
			temp, buf, err = DecodeInt64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			val = strconv.FormatInt(temp, 10)
		}
	case TUint:
		if valRead {
			var temp uint64
			temp, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			val = strconv.FormatUint(temp, 10)
		}
	case TFloat:
		if valRead {
			var temp uint64
			temp, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			if valueLen <= 4 {
				val = strconv.FormatFloat(float64(math.Float32frombits(uint32(temp))), 'f', -1, 32)
			} else {
				val = strconv.FormatFloat(math.Float64frombits(temp), 'f', -1, 64)
			}
		}
	case TBytes:
		if valRead {
			var size uint64
			size, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			if uint64(len(buf)) < size {
				return buf, ErrShortBuffer
			}
			val = string(buf[:size])
			buf = buf[size:]
		}
	default:
		return buf, errors.New("invalid string type")
	}

	if p != nil {
		if d.isPtr {
			*(**string)(p) = &val
		} else {
			*(*string)(p) = val
		}
	}
	return buf, nil
}

// ===================== BytesDescriptor =====================

func NewBytesDescriptor(offset uintptr, isPtr bool) Descriptor {
	return &BytesDescriptor{
		offset: offset,
		isPtr:  isPtr,
	}
}

type BytesDescriptor struct {
	offset uintptr
	isPtr  bool
}

// WithOffset 绑定宿主偏移（tag 反射构建用）。
func (d *BytesDescriptor) WithOffset(offset uintptr) Descriptor {
	d.offset = offset
	return d
}

func (d *BytesDescriptor) IsEmpty(p unsafe.Pointer) bool {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return true
		}
	}
	if ptr == nil {
		return true
	} else if len(*(*[]byte)(ptr)) == 0 {
		return !d.isPtr
	}
	return false
}

func (d *BytesDescriptor) GetValue(p unsafe.Pointer) unsafe.Pointer {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return nil
		}
	}
	return ptr
}

func (d *BytesDescriptor) SetValue(p unsafe.Pointer) unsafe.Pointer {
	if p != nil {
		return unsafe.Add(p, d.offset)
	}
	return nil
}

func (d *BytesDescriptor) Encode(buf []byte, p unsafe.Pointer, id *uint16) []byte {
	var val []byte
	if id != nil {
		if (d.isPtr && p == nil) || (!d.isPtr && (p == nil || len(*(*[]byte)(p)) == 0)) {
			return buf
		}

		val = *(*[]byte)(p)
		buf = WriterType(buf, TBytes, LengthId(*id), LengthUint(uint64(len(val))))
		buf = WriterId(buf, *id)
	} else {
		if p == nil {
			if !d.isPtr {
				return buf
			}
			return WriterType(buf, TBytes, 0, 1)
		}

		val = *(*[]byte)(p)
		if len(val) == 0 {
			return WriterType(buf, TBytes, 0, 1)
		}
		buf = WriterType(buf, TBytes, 1, LengthUint(uint64(len(val))))
	}
	buf = EncodeUint64(buf, uint64(len(val)))
	return append(buf, val...)
}

func (d *BytesDescriptor) Decode(buf []byte, p unsafe.Pointer, typ Type, valRead bool, valueLen uint8) ([]byte, error) {
	var val []byte
	var err error
	switch typ {
	case TBool:
		if 2 == valueLen {
			val = []byte("true")
		} else {
			val = []byte("false")
		}
	case TInt:
		if valRead {
			var temp int64
			temp, buf, err = DecodeInt64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			val = []byte(strconv.FormatInt(temp, 10))
		}
	case TUint:
		if valRead {
			var temp uint64
			temp, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			val = []byte(strconv.FormatUint(temp, 10))
		}
	case TFloat:
		if valRead {
			var temp uint64
			temp, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			if valueLen <= 4 {
				val = []byte(strconv.FormatFloat(float64(math.Float32frombits(uint32(temp))), 'f', -1, 32))
			} else {
				val = []byte(strconv.FormatFloat(math.Float64frombits(temp), 'f', -1, 64))
			}
		}
	case TBytes:
		if valRead {
			var size uint64
			size, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			if uint64(len(buf)) < size {
				return buf, ErrShortBuffer
			}
			// 保持零拷贝，但 append 不得覆盖后续字段。
			val = buf[:size:size]
			buf = buf[size:]
		}
	default:
		return buf, errors.New("invalid bytes type")
	}

	if p != nil {
		if d.isPtr {
			*(**[]byte)(p) = &val
		} else {
			*(*[]byte)(p) = val
		}
	}
	return buf, nil
}

// ===================== Int64Descriptor =====================

func NewInt64Descriptor(offset uintptr, isPtr bool) Descriptor {
	return &Int64Descriptor{
		offset: offset,
		isPtr:  isPtr,
	}
}

type Int64Descriptor struct {
	offset uintptr
	isPtr  bool
}

// WithOffset 绑定宿主偏移（tag 反射构建用）。
func (d *Int64Descriptor) WithOffset(offset uintptr) Descriptor {
	d.offset = offset
	return d
}

func (d *Int64Descriptor) IsEmpty(p unsafe.Pointer) bool {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return true
		}
	}
	if ptr == nil {
		return true
	} else if *(*int64)(ptr) == 0 {
		return !d.isPtr
	}
	return false
}

func (d *Int64Descriptor) GetValue(p unsafe.Pointer) unsafe.Pointer {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return nil
		}
	}
	return ptr
}

func (d *Int64Descriptor) SetValue(p unsafe.Pointer) unsafe.Pointer {
	if p != nil {
		return unsafe.Add(p, d.offset)
	}
	return nil
}

func (d *Int64Descriptor) Encode(buf []byte, p unsafe.Pointer, id *uint16) []byte {
	var val int64
	if id != nil {
		if (d.isPtr && p == nil) || (!d.isPtr && (p == nil || *(*int64)(p) == 0)) {
			return buf
		}

		val = *(*int64)(p)
		buf = WriterType(buf, TInt, LengthId(*id), LengthInt(val))
		buf = WriterId(buf, *id)
	} else {
		if p == nil {
			if !d.isPtr {
				return buf
			}
			return WriterType(buf, TInt, 0, 1)
		}

		val = *(*int64)(p)
		if val == 0 {
			return WriterType(buf, TInt, 0, 1)
		}
		buf = WriterType(buf, TInt, 1, LengthInt(val))
	}
	return WriterInt64(buf, val)
}

func (d *Int64Descriptor) Decode(buf []byte, p unsafe.Pointer, typ Type, valRead bool, valueLen uint8) ([]byte, error) {
	var val int64
	var err error
	switch typ {
	case TBool:
		if 2 == valueLen {
			val = 1
		}
	case TInt:
		if valRead {
			val, buf, err = DecodeInt64(buf, valueLen)
			if err != nil {
				return buf, err
			}
		}
	case TUint:
		if valRead {
			var temp uint64
			temp, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			val = int64(temp)
		}
	case TFloat:
		if valRead {
			var temp uint64
			temp, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			if valueLen <= 4 {
				val = int64(math.Float32frombits(uint32(temp)))
			} else {
				val = int64(math.Float64frombits(temp))
			}
		}
	case TBytes:
		if valRead {
			var size uint64
			size, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			if uint64(len(buf)) < size {
				return buf, ErrShortBuffer
			}
			val, err = strconv.ParseInt(string(buf[:size]), 10, 64)
			if err != nil {
				return buf, err
			}
			buf = buf[size:]
		}
	default:
		return buf, errors.New("invalid int64 type")
	}

	if p != nil {
		if d.isPtr {
			*(**int64)(p) = &val
		} else {
			*(*int64)(p) = val
		}
	}
	return buf, nil
}

// ===================== Int32Descriptor =====================

func NewInt32Descriptor(offset uintptr, isPtr bool) Descriptor {
	return &Int32Descriptor{
		offset: offset,
		isPtr:  isPtr,
	}
}

type Int32Descriptor struct {
	offset uintptr
	isPtr  bool
}

// WithOffset 绑定宿主偏移（tag 反射构建用）。
func (d *Int32Descriptor) WithOffset(offset uintptr) Descriptor {
	d.offset = offset
	return d
}

func (d *Int32Descriptor) IsEmpty(p unsafe.Pointer) bool {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return true
		}
	}
	if ptr == nil {
		return true
	} else if *(*int32)(ptr) == 0 {
		return !d.isPtr
	}
	return false
}

func (d *Int32Descriptor) GetValue(p unsafe.Pointer) unsafe.Pointer {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return nil
		}
	}
	return ptr
}

func (d *Int32Descriptor) SetValue(p unsafe.Pointer) unsafe.Pointer {
	if p != nil {
		return unsafe.Add(p, d.offset)
	}
	return nil
}

func (d *Int32Descriptor) Encode(buf []byte, p unsafe.Pointer, id *uint16) []byte {
	var val int32
	if id != nil {
		if (d.isPtr && p == nil) || (!d.isPtr && (p == nil || *(*int32)(p) == 0)) {
			return buf
		}

		val = *(*int32)(p)
		buf = WriterType(buf, TInt, LengthId(*id), LengthInt(int64(val)))
		buf = WriterId(buf, *id)
	} else {
		if p == nil {
			if !d.isPtr {
				return buf
			}
			return WriterType(buf, TInt, 0, 1)
		}

		val = *(*int32)(p)
		if val == 0 {
			return WriterType(buf, TInt, 0, 1)
		}
		buf = WriterType(buf, TInt, 1, LengthInt(int64(val)))
	}
	return WriterInt64(buf, int64(val))
}

func (d *Int32Descriptor) Decode(buf []byte, p unsafe.Pointer, typ Type, valRead bool, valueLen uint8) ([]byte, error) {
	var val int64
	var err error
	switch typ {
	case TBool:
		if 2 == valueLen {
			val = 1
		}
	case TInt:
		if valRead {
			val, buf, err = DecodeInt64(buf, valueLen)
			if err != nil {
				return buf, err
			}
		}
	case TUint:
		if valRead {
			var temp uint64
			temp, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			val = int64(temp)
		}
	case TFloat:
		if valRead {
			var temp uint64
			temp, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			if valueLen <= 4 {
				val = int64(math.Float32frombits(uint32(temp)))
			} else {
				val = int64(math.Float64frombits(temp))
			}
		}
	case TBytes:
		if valRead {
			var size uint64
			size, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			if uint64(len(buf)) < size {
				return buf, ErrShortBuffer
			}
			val, err = strconv.ParseInt(string(buf[:size]), 10, 64)
			if err != nil {
				return buf, err
			}
			buf = buf[size:]
		}
	default:
		return buf, errors.New("invalid int32 type")
	}

	if p != nil {
		if d.isPtr {
			*(**int32)(p) = new(int32(val))
		} else {
			*(*int32)(p) = int32(val)
		}
	}
	return buf, nil
}

// ===================== Int16Descriptor =====================

func NewInt16Descriptor(offset uintptr, isPtr bool) Descriptor {
	return &Int16Descriptor{
		offset: offset,
		isPtr:  isPtr,
	}
}

type Int16Descriptor struct {
	offset uintptr
	isPtr  bool
}

// WithOffset 绑定宿主偏移（tag 反射构建用）。
func (d *Int16Descriptor) WithOffset(offset uintptr) Descriptor {
	d.offset = offset
	return d
}

func (d *Int16Descriptor) IsEmpty(p unsafe.Pointer) bool {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return true
		}
	}
	if ptr == nil {
		return true
	} else if *(*int16)(ptr) == 0 {
		return !d.isPtr
	}
	return false
}

func (d *Int16Descriptor) GetValue(p unsafe.Pointer) unsafe.Pointer {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return nil
		}
	}
	return ptr
}

func (d *Int16Descriptor) SetValue(p unsafe.Pointer) unsafe.Pointer {
	if p != nil {
		return unsafe.Add(p, d.offset)
	}
	return nil
}

func (d *Int16Descriptor) Encode(buf []byte, p unsafe.Pointer, id *uint16) []byte {
	var val int16
	if id != nil {
		if (d.isPtr && p == nil) || (!d.isPtr && (p == nil || *(*int16)(p) == 0)) {
			return buf
		}

		val = *(*int16)(p)
		buf = WriterType(buf, TInt, LengthId(*id), LengthInt(int64(val)))
		buf = WriterId(buf, *id)
	} else {
		if p == nil {
			if !d.isPtr {
				return buf
			}
			return WriterType(buf, TInt, 0, 1)
		}

		val = *(*int16)(p)
		if val == 0 {
			return WriterType(buf, TInt, 0, 1)
		}
		buf = WriterType(buf, TInt, 1, LengthInt(int64(val)))
	}
	return WriterInt64(buf, int64(val))
}

func (d *Int16Descriptor) Decode(buf []byte, p unsafe.Pointer, typ Type, valRead bool, valueLen uint8) ([]byte, error) {
	var val int64
	var err error
	switch typ {
	case TBool:
		if 2 == valueLen {
			val = 1
		}
	case TInt:
		if valRead {
			val, buf, err = DecodeInt64(buf, valueLen)
			if err != nil {
				return buf, err
			}
		}
	case TUint:
		if valRead {
			var temp uint64
			temp, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			val = int64(temp)
		}
	case TFloat:
		if valRead {
			var temp uint64
			temp, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			if valueLen <= 4 {
				val = int64(math.Float32frombits(uint32(temp)))
			} else {
				val = int64(math.Float64frombits(temp))
			}
		}
	case TBytes:
		if valRead {
			var size uint64
			size, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			if uint64(len(buf)) < size {
				return buf, ErrShortBuffer
			}
			val, err = strconv.ParseInt(string(buf[:size]), 10, 64)
			if err != nil {
				return buf, err
			}
			buf = buf[size:]
		}
	default:
		return buf, errors.New("invalid int16 type")
	}

	if p != nil {
		if d.isPtr {
			*(**int16)(p) = new(int16(val))
		} else {
			*(*int16)(p) = int16(val)
		}
	}
	return buf, nil
}

// ===================== Int8Descriptor =====================

func NewInt8Descriptor(offset uintptr, isPtr bool) Descriptor {
	return &Int8Descriptor{
		offset: offset,
		isPtr:  isPtr,
	}
}

type Int8Descriptor struct {
	offset uintptr
	isPtr  bool
}

// WithOffset 绑定宿主偏移（tag 反射构建用）。
func (d *Int8Descriptor) WithOffset(offset uintptr) Descriptor {
	d.offset = offset
	return d
}

func (d *Int8Descriptor) IsEmpty(p unsafe.Pointer) bool {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return true
		}
	}
	if ptr == nil {
		return true
	} else if *(*int8)(ptr) == 0 {
		return !d.isPtr
	}
	return false
}

func (d *Int8Descriptor) GetValue(p unsafe.Pointer) unsafe.Pointer {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return nil
		}
	}
	return ptr
}

func (d *Int8Descriptor) SetValue(p unsafe.Pointer) unsafe.Pointer {
	if p != nil {
		return unsafe.Add(p, d.offset)
	}
	return nil
}

func (d *Int8Descriptor) Encode(buf []byte, p unsafe.Pointer, id *uint16) []byte {
	var val int8
	if id != nil {
		if (d.isPtr && p == nil) || (!d.isPtr && (p == nil || *(*int8)(p) == 0)) {
			return buf
		}

		val = *(*int8)(p)
		buf = WriterType(buf, TInt, LengthId(*id), LengthInt(int64(val)))
		buf = WriterId(buf, *id)
	} else {
		if p == nil {
			if !d.isPtr {
				return buf
			}
			return WriterType(buf, TInt, 0, 1)
		}

		val = *(*int8)(p)
		if val == 0 {
			return WriterType(buf, TInt, 0, 1)
		}
		buf = WriterType(buf, TInt, 1, LengthInt(int64(val)))
	}
	return WriterInt64(buf, int64(val))
}

func (d *Int8Descriptor) Decode(buf []byte, p unsafe.Pointer, typ Type, valRead bool, valueLen uint8) ([]byte, error) {
	var val int64
	var err error
	switch typ {
	case TBool:
		if 2 == valueLen {
			val = 1
		}
	case TInt:
		if valRead {
			val, buf, err = DecodeInt64(buf, valueLen)
			if err != nil {
				return buf, err
			}
		}
	case TUint:
		if valRead {
			var temp uint64
			temp, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			val = int64(temp)
		}
	case TFloat:
		if valRead {
			var temp uint64
			temp, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			if valueLen <= 4 {
				val = int64(math.Float32frombits(uint32(temp)))
			} else {
				val = int64(math.Float64frombits(temp))
			}
		}
	case TBytes:
		if valRead {
			var size uint64
			size, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			if uint64(len(buf)) < size {
				return buf, ErrShortBuffer
			}
			val, err = strconv.ParseInt(string(buf[:size]), 10, 64)
			if err != nil {
				return buf, err
			}
			buf = buf[size:]
		}
	default:
		return buf, errors.New("invalid int8 type")
	}

	if p != nil {
		if d.isPtr {
			*(**int8)(p) = new(int8(val))
		} else {
			*(*int8)(p) = int8(val)
		}
	}
	return buf, nil
}

// ===================== Uint64Descriptor =====================

func NewUint64Descriptor(offset uintptr, isPtr bool) Descriptor {
	return &Uint64Descriptor{
		offset: offset,
		isPtr:  isPtr,
	}
}

type Uint64Descriptor struct {
	offset uintptr
	isPtr  bool
}

// WithOffset 绑定宿主偏移（tag 反射构建用）。
func (d *Uint64Descriptor) WithOffset(offset uintptr) Descriptor {
	d.offset = offset
	return d
}

func (d *Uint64Descriptor) IsEmpty(p unsafe.Pointer) bool {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return true
		}
	}
	if ptr == nil {
		return true
	} else if *(*uint64)(ptr) == 0 {
		return !d.isPtr
	}
	return false
}

func (d *Uint64Descriptor) GetValue(p unsafe.Pointer) unsafe.Pointer {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return nil
		}
	}
	return ptr
}

func (d *Uint64Descriptor) SetValue(p unsafe.Pointer) unsafe.Pointer {
	if p != nil {
		return unsafe.Add(p, d.offset)
	}
	return nil
}

func (d *Uint64Descriptor) Encode(buf []byte, p unsafe.Pointer, id *uint16) []byte {
	var val uint64
	if id != nil {
		if (d.isPtr && p == nil) || (!d.isPtr && (p == nil || *(*uint64)(p) == 0)) {
			return buf
		}

		val = *(*uint64)(p)
		buf = WriterType(buf, TUint, LengthId(*id), LengthUint(val))
		buf = WriterId(buf, *id)
	} else {
		if p == nil {
			if !d.isPtr {
				return buf
			}
			return WriterType(buf, TUint, 0, 1)
		}

		val = *(*uint64)(p)
		if val == 0 {
			return WriterType(buf, TUint, 0, 1)
		}
		buf = WriterType(buf, TUint, 1, LengthUint(val))
	}
	return EncodeUint64(buf, val)
}

func (d *Uint64Descriptor) Decode(buf []byte, p unsafe.Pointer, typ Type, valRead bool, valueLen uint8) ([]byte, error) {
	var val uint64
	var err error
	switch typ {
	case TBool:
		if 2 == valueLen {
			val = 1
		}
	case TInt:
		if valRead {
			var temp int64
			temp, buf, err = DecodeInt64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			val = uint64(temp)
		}
	case TUint:
		if valRead {
			val, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
		}
	case TFloat:
		if valRead {
			var temp uint64
			temp, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			if valueLen <= 4 {
				val = uint64(math.Float32frombits(uint32(temp)))
			} else {
				val = uint64(math.Float64frombits(temp))
			}
		}
	case TBytes:
		if valRead {
			var size uint64
			size, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			if uint64(len(buf)) < size {
				return buf, ErrShortBuffer
			}
			val, err = strconv.ParseUint(string(buf[:size]), 10, 64)
			if err != nil {
				return buf, err
			}
			buf = buf[size:]
		}
	default:
		return buf, errors.New("invalid uint64 type")
	}

	if p != nil {
		if d.isPtr {
			*(**uint64)(p) = &val
		} else {
			*(*uint64)(p) = val
		}
	}
	return buf, nil
}

// ===================== Uint32Descriptor =====================

func NewUint32Descriptor(offset uintptr, isPtr bool) Descriptor {
	return &Uint32Descriptor{
		offset: offset,
		isPtr:  isPtr,
	}
}

type Uint32Descriptor struct {
	offset uintptr
	isPtr  bool
}

// WithOffset 绑定宿主偏移（tag 反射构建用）。
func (d *Uint32Descriptor) WithOffset(offset uintptr) Descriptor {
	d.offset = offset
	return d
}

func (d *Uint32Descriptor) IsEmpty(p unsafe.Pointer) bool {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return true
		}
	}
	if ptr == nil {
		return true
	} else if *(*uint32)(ptr) == 0 {
		return !d.isPtr
	}
	return false
}

func (d *Uint32Descriptor) GetValue(p unsafe.Pointer) unsafe.Pointer {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return nil
		}
	}
	return ptr
}

func (d *Uint32Descriptor) SetValue(p unsafe.Pointer) unsafe.Pointer {
	if p != nil {
		return unsafe.Add(p, d.offset)
	}
	return nil
}

func (d *Uint32Descriptor) Encode(buf []byte, p unsafe.Pointer, id *uint16) []byte {
	var val uint32
	if id != nil {
		if (d.isPtr && p == nil) || (!d.isPtr && (p == nil || *(*uint32)(p) == 0)) {
			return buf
		}

		val = *(*uint32)(p)
		buf = WriterType(buf, TUint, LengthId(*id), LengthUint(uint64(val)))
		buf = WriterId(buf, *id)
	} else {
		if p == nil {
			if !d.isPtr {
				return buf
			}
			return WriterType(buf, TUint, 0, 1)
		}

		val = *(*uint32)(p)
		if val == 0 {
			return WriterType(buf, TUint, 0, 1)
		}
		buf = WriterType(buf, TUint, 1, LengthUint(uint64(val)))
	}
	return EncodeUint64(buf, uint64(val))
}

func (d *Uint32Descriptor) Decode(buf []byte, p unsafe.Pointer, typ Type, valRead bool, valueLen uint8) ([]byte, error) {
	var val uint64
	var err error
	switch typ {
	case TBool:
		if 2 == valueLen {
			val = 1
		}
	case TInt:
		if valRead {
			var temp int64
			temp, buf, err = DecodeInt64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			val = uint64(temp)
		}
	case TUint:
		if valRead {
			val, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
		}
	case TFloat:
		if valRead {
			var temp uint64
			temp, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			if valueLen <= 4 {
				val = uint64(math.Float32frombits(uint32(temp)))
			} else {
				val = uint64(math.Float64frombits(temp))
			}
		}
	case TBytes:
		if valRead {
			var size uint64
			size, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			if uint64(len(buf)) < size {
				return buf, ErrShortBuffer
			}
			val, err = strconv.ParseUint(string(buf[:size]), 10, 64)
			if err != nil {
				return buf, err
			}
			buf = buf[size:]
		}
	default:
		return buf, errors.New("invalid uint32 type")
	}

	if p != nil {
		if d.isPtr {
			*(**uint32)(p) = new(uint32(val))
		} else {
			*(*uint32)(p) = uint32(val)
		}
	}
	return buf, nil
}

// ===================== Uint16Descriptor =====================

func NewUint16Descriptor(offset uintptr, isPtr bool) Descriptor {
	return &Uint16Descriptor{
		offset: offset,
		isPtr:  isPtr,
	}
}

type Uint16Descriptor struct {
	offset uintptr
	isPtr  bool
}

// WithOffset 绑定宿主偏移（tag 反射构建用）。
func (d *Uint16Descriptor) WithOffset(offset uintptr) Descriptor {
	d.offset = offset
	return d
}

func (d *Uint16Descriptor) IsEmpty(p unsafe.Pointer) bool {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return true
		}
	}
	if ptr == nil {
		return true
	} else if *(*uint16)(ptr) == 0 {
		return !d.isPtr
	}
	return false
}

func (d *Uint16Descriptor) GetValue(p unsafe.Pointer) unsafe.Pointer {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return nil
		}
	}
	return ptr
}

func (d *Uint16Descriptor) SetValue(p unsafe.Pointer) unsafe.Pointer {
	if p != nil {
		return unsafe.Add(p, d.offset)
	}
	return nil
}

func (d *Uint16Descriptor) Encode(buf []byte, p unsafe.Pointer, id *uint16) []byte {
	var val uint16
	if id != nil {
		if (d.isPtr && p == nil) || (!d.isPtr && (p == nil || *(*uint16)(p) == 0)) {
			return buf
		}

		val = *(*uint16)(p)
		buf = WriterType(buf, TUint, LengthId(*id), LengthUint(uint64(val)))
		buf = WriterId(buf, *id)
	} else {
		if p == nil {
			if !d.isPtr {
				return buf
			}
			return WriterType(buf, TUint, 0, 1)
		}

		val = *(*uint16)(p)
		if val == 0 {
			return WriterType(buf, TUint, 0, 1)
		}
		buf = WriterType(buf, TUint, 1, LengthUint(uint64(val)))
	}
	return EncodeUint64(buf, uint64(val))
}

func (d *Uint16Descriptor) Decode(buf []byte, p unsafe.Pointer, typ Type, valRead bool, valueLen uint8) ([]byte, error) {
	var val uint64
	var err error
	switch typ {
	case TBool:
		if 2 == valueLen {
			val = 1
		}
	case TInt:
		if valRead {
			var temp int64
			temp, buf, err = DecodeInt64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			val = uint64(temp)
		}
	case TUint:
		if valRead {
			val, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
		}
	case TFloat:
		if valRead {
			var temp uint64
			temp, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			if valueLen <= 4 {
				val = uint64(math.Float32frombits(uint32(temp)))
			} else {
				val = uint64(math.Float64frombits(temp))
			}
		}
	case TBytes:
		if valRead {
			var size uint64
			size, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			if uint64(len(buf)) < size {
				return buf, ErrShortBuffer
			}
			val, err = strconv.ParseUint(string(buf[:size]), 10, 64)
			if err != nil {
				return buf, err
			}
			buf = buf[size:]
		}
	default:
		return buf, errors.New("invalid uint16 type")
	}

	if p != nil {
		if d.isPtr {
			*(**uint16)(p) = new(uint16(val))
		} else {
			*(*uint16)(p) = uint16(val)
		}
	}
	return buf, nil
}

// ===================== Uint8Descriptor =====================

func NewUint8Descriptor(offset uintptr, isPtr bool) Descriptor {
	return &Uint8Descriptor{
		offset: offset,
		isPtr:  isPtr,
	}
}

type Uint8Descriptor struct {
	offset uintptr
	isPtr  bool
}

// WithOffset 绑定宿主偏移（tag 反射构建用）。
func (d *Uint8Descriptor) WithOffset(offset uintptr) Descriptor {
	d.offset = offset
	return d
}

func (d *Uint8Descriptor) IsEmpty(p unsafe.Pointer) bool {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return true
		}
	}
	return *(*uint8)(ptr) == 0
}

func (d *Uint8Descriptor) GetValue(p unsafe.Pointer) unsafe.Pointer {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return nil
		}
	}
	return ptr
}

func (d *Uint8Descriptor) SetValue(p unsafe.Pointer) unsafe.Pointer {
	if p != nil {
		return unsafe.Add(p, d.offset)
	}
	return nil
}

func (d *Uint8Descriptor) Encode(buf []byte, p unsafe.Pointer, id *uint16) []byte {
	if p == nil || *(*uint8)(p) == 0 {
		if id != nil {
			return buf
		} else if p != nil {
			return WriterType(buf, TUint, 2, 1)
		} else {
			return WriterType(buf, TUint, 0, 1)
		}
	}

	val := *(*uint8)(p)
	if id == nil {
		buf = WriterType(buf, TUint, 1, LengthUint(uint64(val)))
	} else {
		buf = WriterType(buf, TUint, LengthId(*id), LengthUint(uint64(val)))
		buf = WriterId(buf, *id)
	}
	return EncodeUint64(buf, uint64(val))
}

func (d *Uint8Descriptor) Decode(buf []byte, p unsafe.Pointer, typ Type, valRead bool, valueLen uint8) ([]byte, error) {
	var val uint64
	var err error
	switch typ {
	case TBool:
		if 2 == valueLen {
			val = 1
		}
	case TInt:
		if valRead {
			var temp int64
			temp, buf, err = DecodeInt64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			val = uint64(temp)
		}
	case TUint:
		if valRead {
			val, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
		}
	case TFloat:
		if valRead {
			var temp uint64
			temp, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			if valueLen <= 4 {
				val = uint64(math.Float32frombits(uint32(temp)))
			} else {
				val = uint64(math.Float64frombits(temp))
			}
		}
	case TBytes:
		if valRead {
			var size uint64
			size, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			if uint64(len(buf)) < size {
				return buf, ErrShortBuffer
			}
			val, err = strconv.ParseUint(string(buf[:size]), 10, 64)
			if err != nil {
				return buf, err
			}
			buf = buf[size:]
		}
	default:
		return buf, errors.New("invalid uint8 type")
	}

	if p != nil {
		if d.isPtr {
			*(**uint8)(p) = new(uint8(val))
		} else {
			*(*uint8)(p) = uint8(val)
		}
	}
	return buf, nil
}

// ===================== DoubleDescriptor =====================

func NewDoubleDescriptor(offset uintptr, isPtr bool) Descriptor {
	return &DoubleDescriptor{
		offset: offset,
		isPtr:  isPtr,
	}
}

type DoubleDescriptor struct {
	offset uintptr
	isPtr  bool
}

// WithOffset 绑定宿主偏移（tag 反射构建用）。
func (d *DoubleDescriptor) WithOffset(offset uintptr) Descriptor {
	d.offset = offset
	return d
}

func (d *DoubleDescriptor) IsEmpty(p unsafe.Pointer) bool {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return true
		}
	}
	if ptr == nil {
		return true
	} else if *(*float64)(ptr) == 0 {
		return !d.isPtr
	}
	return false
}

func (d *DoubleDescriptor) GetValue(p unsafe.Pointer) unsafe.Pointer {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return nil
		}
	}
	return ptr
}

func (d *DoubleDescriptor) SetValue(p unsafe.Pointer) unsafe.Pointer {
	if p != nil {
		return unsafe.Add(p, d.offset)
	}
	return nil
}

func (d *DoubleDescriptor) Encode(buf []byte, p unsafe.Pointer, id *uint16) []byte {
	if p == nil {
		if id == nil && d.isPtr {
			return WriterType(buf, TFloat, 0, 1)
		}
		return buf
	}
	val := *(*float64)(p)
	bits := math.Float64bits(val)
	// 解码端将 1~4 字节视为 float32。非零 float64 即使高位全零也至少写 5 字节。
	width := LengthUint(bits)
	if bits != 0 && width < 5 {
		width = 5
	}
	if id != nil {
		if !d.isPtr && val == 0 {
			return buf
		}
		buf = WriterType(buf, TFloat, LengthId(*id), width)
		buf = WriterId(buf, *id)
	} else {
		if bits == 0 {
			return WriterType(buf, TFloat, 0, 1)
		}
		buf = WriterType(buf, TFloat, 1, width)
	}
	var raw [8]byte
	binary.LittleEndian.PutUint64(raw[:], bits)
	return append(buf, raw[:width]...)
}

func (d *DoubleDescriptor) Decode(buf []byte, p unsafe.Pointer, typ Type, valRead bool, valueLen uint8) ([]byte, error) {
	var val float64
	var err error
	switch typ {
	case TBool:
		if 2 == valueLen {
			val = 1
		}
	case TInt:
		if valRead {
			var temp int64
			temp, buf, err = DecodeInt64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			val = float64(temp)
		}
	case TUint:
		if valRead {
			var temp uint64
			temp, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			val = float64(temp)
		}
	case TFloat:
		if valRead {
			var temp uint64
			temp, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			if valueLen <= 4 {
				val = float64(math.Float32frombits(uint32(temp)))
			} else {
				val = math.Float64frombits(temp)
			}
		}
	case TBytes:
		if valRead {
			var size uint64
			size, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			if uint64(len(buf)) < size {
				return buf, ErrShortBuffer
			}
			val, err = strconv.ParseFloat(string(buf[:size]), 64)
			if err != nil {
				return buf, err
			}
			buf = buf[size:]
		}
	default:
		return buf, errors.New("invalid double type")
	}

	if p != nil {
		if d.isPtr {
			*(**float64)(p) = new(val)
		} else {
			*(*float64)(p) = val
		}
	}
	return buf, nil
}

// ===================== FloatDescriptor =====================

func NewFloatDescriptor(offset uintptr, isPtr bool) Descriptor {
	return &FloatDescriptor{
		offset: offset,
		isPtr:  isPtr,
	}
}

type FloatDescriptor struct {
	offset uintptr
	isPtr  bool
}

// WithOffset 绑定宿主偏移（tag 反射构建用）。
func (d *FloatDescriptor) WithOffset(offset uintptr) Descriptor {
	d.offset = offset
	return d
}

func (d *FloatDescriptor) IsEmpty(p unsafe.Pointer) bool {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return true
		}
	}
	if ptr == nil {
		return true
	} else if *(*float32)(ptr) == 0 {
		return !d.isPtr
	}
	return false
}

func (d *FloatDescriptor) GetValue(p unsafe.Pointer) unsafe.Pointer {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return nil
		}
	}
	return ptr
}

func (d *FloatDescriptor) SetValue(p unsafe.Pointer) unsafe.Pointer {
	if p != nil {
		return unsafe.Add(p, d.offset)
	}
	return nil
}

func (d *FloatDescriptor) Encode(buf []byte, p unsafe.Pointer, id *uint16) []byte {
	var val uint32
	if id != nil {
		if (d.isPtr && p == nil) || (!d.isPtr && (p == nil || *(*float32)(p) == 0)) {
			return buf
		}

		val = *(*uint32)(p)
		buf = WriterType(buf, TFloat, LengthId(*id), LengthUint(uint64(val)))
		buf = WriterId(buf, *id)
	} else {
		if p == nil {
			if !d.isPtr {
				return buf
			}
			return WriterType(buf, TFloat, 0, 1)
		}
		val = *(*uint32)(p)
		if val == 0 {
			return WriterType(buf, TFloat, 0, 1)
		}
		buf = WriterType(buf, TFloat, 1, LengthUint(uint64(val)))
	}
	return EncodeUint64(buf, uint64(val))
}

func (d *FloatDescriptor) Decode(buf []byte, p unsafe.Pointer, typ Type, valRead bool, valueLen uint8) ([]byte, error) {
	var val float32
	var err error
	switch typ {
	case TBool:
		if 2 == valueLen {
			val = 1
		}
	case TInt:
		if valRead {
			var temp int64
			temp, buf, err = DecodeInt64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			val = float32(temp)
		}
	case TUint:
		if valRead {
			var temp uint64
			temp, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			val = float32(temp)
		}
	case TFloat:
		if valRead {
			var temp uint64
			temp, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			if valueLen <= 4 {
				// 避免经 float64 中转时改变 NaN 的位模式。
				val = math.Float32frombits(uint32(temp))
			} else {
				val = float32(math.Float64frombits(temp))
			}
		}
	case TBytes:
		if valRead {
			var size uint64
			size, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			if uint64(len(buf)) < size {
				return buf, ErrShortBuffer
			}
			parsed, err := strconv.ParseFloat(string(buf[:size]), 32)
			if err != nil {
				return buf, err
			}
			val = float32(parsed)
			buf = buf[size:]
		}
	default:
		return buf, errors.New("invalid float type")
	}

	if p != nil {
		if d.isPtr {
			*(**float32)(p) = new(val)
		} else {
			*(*float32)(p) = val
		}
	}
	return buf, nil
}

// ===================== BoolDescriptor =====================

func NewBoolDescriptor(offset uintptr, isPtr bool) Descriptor {
	return &BoolDescriptor{
		offset: offset,
		isPtr:  isPtr,
	}
}

type BoolDescriptor struct {
	offset uintptr
	isPtr  bool
}

// WithOffset 绑定宿主偏移（tag 反射构建用）。
func (d *BoolDescriptor) WithOffset(offset uintptr) Descriptor {
	d.offset = offset
	return d
}

func (d *BoolDescriptor) IsEmpty(p unsafe.Pointer) bool {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return true
		}
	}

	if d.isPtr {
		if p == nil {
			return true
		} else if *(*bool)(ptr) {
			return false
		} else {
			return false
		}
	} else {
		if p == nil {
			return true
		} else if *(*bool)(ptr) {
			return false
		} else {
			return true
		}
	}
}

func (d *BoolDescriptor) GetValue(p unsafe.Pointer) unsafe.Pointer {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return nil
		}
	}
	return ptr
}

func (d *BoolDescriptor) SetValue(p unsafe.Pointer) unsafe.Pointer {
	if p != nil {
		return unsafe.Add(p, d.offset)
	}
	return nil
}

func (d *BoolDescriptor) Encode(buf []byte, p unsafe.Pointer, id *uint16) []byte {
	if id != nil {
		idLen := LengthId(*id)
		if d.isPtr {
			if p == nil {
				return buf
			} else if *(*bool)(p) {
				buf = WriterType(buf, TBool, idLen, 2)
			} else {
				buf = WriterType(buf, TBool, idLen, 1)
			}
		} else {
			if p == nil {
				return buf
			} else if *(*bool)(p) {
				buf = WriterType(buf, TBool, idLen, 2)
			} else {
				return buf
			}
		}
		return WriterId(buf, *id)
	} else {
		if d.isPtr {
			if p == nil {
				buf = WriterType(buf, TBool, 0, 1)
			} else if *(*bool)(p) {
				buf = WriterType(buf, TBool, 1, 2)
			} else {
				buf = WriterType(buf, TBool, 1, 1)
			}
		} else {
			if p == nil {
			} else if *(*bool)(p) {
				buf = WriterType(buf, TBool, 1, 2)
			} else {
				buf = WriterType(buf, TBool, 1, 1)
			}
		}
		return buf
	}
}

func (d *BoolDescriptor) Decode(buf []byte, p unsafe.Pointer, typ Type, valRead bool, valueLen uint8) ([]byte, error) {
	var val bool
	var err error
	switch typ {
	case TBool:
		val = 2 == valueLen
	case TInt:
		if valRead {
			var temp int64
			temp, buf, err = DecodeInt64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			val = temp != 0
		}
	case TUint:
		if valRead {
			var temp uint64
			temp, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			val = temp != 0
		}
	case TFloat:
		if valRead {
			var temp uint64
			temp, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			if valueLen <= 4 {
				val = 0 != math.Float32frombits(uint32(temp))
			} else {
				val = 0 != math.Float64frombits(temp)
			}
		}
	case TBytes:
		if valRead {
			var size uint64
			size, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			if uint64(len(buf)) < size {
				return buf, ErrShortBuffer
			}
			val = "true" == strings.ToLower(string(buf[:size]))
			buf = buf[size:]
		}
	default:
		return buf, errors.New("invalid bool type")
	}

	if p != nil {
		if d.isPtr {
			*(**bool)(p) = &val
		} else {
			*(*bool)(p) = val
		}
	}
	return buf, nil
}

// ===================== TimeDescriptor =====================

func NewTimeDescriptor(offset uintptr, isPtr bool) Descriptor {
	return &TimeDescriptor{
		offset: offset,
		isPtr:  isPtr,
	}
}

type TimeDescriptor struct {
	offset uintptr
	isPtr  bool
}

// WithOffset 绑定宿主偏移（tag 反射构建用）。
func (d *TimeDescriptor) WithOffset(offset uintptr) Descriptor {
	d.offset = offset
	return d
}

func (d *TimeDescriptor) IsEmpty(p unsafe.Pointer) bool {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return true
		}
	}
	if ptr == nil {
		return true
	} else if (*(*time.Time)(ptr)).IsZero() {
		return !d.isPtr
	}
	return false
}

func (d *TimeDescriptor) GetValue(p unsafe.Pointer) unsafe.Pointer {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return nil
		}
	}
	return ptr
}

func (d *TimeDescriptor) SetValue(p unsafe.Pointer) unsafe.Pointer {
	if p != nil {
		return unsafe.Add(p, d.offset)
	}
	return nil
}

func (d *TimeDescriptor) Encode(buf []byte, p unsafe.Pointer, id *uint16) []byte {
	var val time.Time
	if id != nil {
		if (d.isPtr && p == nil) || (!d.isPtr && (p == nil || (*(*time.Time)(p)).IsZero())) {
			return buf
		}

		val = (*(*time.Time)(p))
		buf = WriterType(buf, TBytes, LengthId(*id), 1)
		buf = WriterId(buf, *id)
	} else {
		if p == nil {
			if !d.isPtr {
				return buf
			}
			return WriterType(buf, TBytes, 0, 1)
		}

		val = (*(*time.Time)(p))
		if (*(*time.Time)(p)).IsZero() {
			return WriterType(buf, TBytes, 0, 1)
		}
		buf = WriterType(buf, TBytes, 1, 1)
	}
	buf = EncodeUint64(buf, 9)
	return EncodeTime(buf, &val)
}

func (d *TimeDescriptor) Decode(buf []byte, p unsafe.Pointer, typ Type, valRead bool, valueLen uint8) ([]byte, error) {
	var val time.Time
	var err error
	switch typ {
	case TBytes:
		if valRead {
			var size uint64
			size, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			if uint64(len(buf)) < size {
				return buf, ErrShortBuffer
			}
			if size != 9 {
				return nil, errors.New("invalid time type")
			}
			val, buf, err = DecodeTime(buf)
			if err != nil {
				return buf, err
			}
		}
	default:
		return buf, errors.New("invalid time type")
	}

	if p != nil {
		if d.isPtr {
			*(**time.Time)(p) = new(val)
		} else {
			*(*time.Time)(p) = val
		}
	}
	return buf, nil
}

// ===================== DecimalDescriptor =====================

func NewDecimalDescriptor(offset uintptr, isPtr bool) Descriptor {
	return &DecimalDescriptor{
		offset: offset,
		isPtr:  isPtr,
	}
}

type DecimalDescriptor struct {
	offset uintptr
	isPtr  bool
}

// WithOffset 绑定宿主偏移（tag 反射构建用）。
func (d *DecimalDescriptor) WithOffset(offset uintptr) Descriptor {
	d.offset = offset
	return d
}

func (d *DecimalDescriptor) IsEmpty(p unsafe.Pointer) bool {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return true
		}
	}
	if ptr == nil {
		return true
	} else if (*(*decimal.Decimal)(ptr)).IsZero() {
		return !d.isPtr
	}
	return false
}

func (d *DecimalDescriptor) GetValue(p unsafe.Pointer) unsafe.Pointer {
	ptr := unsafe.Add(p, d.offset)
	if d.isPtr {
		ptr = *(*unsafe.Pointer)(ptr)
		if ptr == nil {
			return nil
		}
	}
	return ptr
}

func (d *DecimalDescriptor) SetValue(p unsafe.Pointer) unsafe.Pointer {
	if p != nil {
		return unsafe.Add(p, d.offset)
	}
	return nil
}

func (d *DecimalDescriptor) Encode(buf []byte, p unsafe.Pointer, id *uint16) []byte {
	var val string
	if id != nil {
		if (d.isPtr && p == nil) || (!d.isPtr && (p == nil || (*(*decimal.Decimal)(p)).IsZero())) {
			return buf
		}

		val = (*(*decimal.Decimal)(p)).String()
		buf = WriterType(buf, TBytes, LengthId(*id), LengthUint(uint64(len(val))))
		buf = WriterId(buf, *id)
	} else {
		if p == nil {
			if !d.isPtr {
				return buf
			}
			return WriterType(buf, TBytes, 0, 1)
		}
		val = (*(*decimal.Decimal)(p)).String()
		if (*(*decimal.Decimal)(p)).IsZero() {
			return WriterType(buf, TBytes, 0, 1)
		}
		buf = WriterType(buf, TBytes, 1, LengthUint(uint64(len(val))))
	}
	buf = EncodeUint64(buf, uint64(len(val)))
	return append(buf, val...)
}

func (d *DecimalDescriptor) Decode(buf []byte, p unsafe.Pointer, typ Type, valRead bool, valueLen uint8) ([]byte, error) {
	var val decimal.Decimal
	var err error
	switch typ {
	case TBool:
		if 2 == valueLen {
			val = decimal.NewFromInt(1)
		}
	case TInt:
		if valRead {
			var temp int64
			temp, buf, err = DecodeInt64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			val = decimal.NewFromInt(temp)
		}
	case TUint:
		if valRead {
			var temp uint64
			temp, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			val = decimal.NewFromUint64(temp)
		}
	case TFloat:
		if valRead {
			var temp uint64
			temp, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			f := math.Float64frombits(temp)
			if valueLen <= 4 {
				f = float64(math.Float32frombits(uint32(temp)))
			}
			if math.IsNaN(f) || math.IsInf(f, 0) {
				return buf, errors.New("hbuf: cannot convert non-finite float to decimal")
			}
			val = decimal.NewFromFloat(f)
		}
	case TBytes:
		if valRead {
			var size uint64
			size, buf, err = DecodeUint64(buf, valueLen)
			if err != nil {
				return buf, err
			}
			if uint64(len(buf)) < size {
				return buf, ErrShortBuffer
			}
			val, err = decimal.NewFromString(string(buf[:size]))
			if err != nil {
				return buf, err
			}
			buf = buf[size:]
		}
	default:
		return buf, errors.New("invalid decimal type")
	}

	if p != nil {
		if d.isPtr {
			*(**decimal.Decimal)(p) = &val
		} else {
			*(*decimal.Decimal)(p) = val
		}
	}
	return buf, nil
}

// ===================== SyncDescriptor =====================

func NewSyncDescriptor(f func() Descriptor) *SyncDescriptor {
	return &SyncDescriptor{
		f: f,
	}
}

type SyncDescriptor struct {
	once sync.Once
	desc Descriptor
	f    func() Descriptor
}

func (s *SyncDescriptor) Desc() Descriptor {
	s.once.Do(func() {
		s.desc = s.f()
	})
	return s.desc
}
