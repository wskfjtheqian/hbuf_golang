package hbuf

import (
	"encoding/binary"
	"errors"
	"time"
)

var ErrShortBuffer = errors.New("hbuf: short buffer")

func DecodeType(buf []byte) (typ Type, idLen uint8, valueLen uint8, ret []byte, err error) {
	if len(buf) < 1 {
		return 0, 0, 0, buf, ErrShortBuffer
	}
	b := buf[0]
	typ = Type(b >> 5 & 0b111)
	valueLen = (b >> 2 & 0b111) + 1
	idLen = b & 0b11
	if idLen == 3 || (typ == TBool && valueLen > 2) {
		return 0, 0, 0, buf, errors.New("hbuf: invalid tag")
	}
	ret = buf[1:]
	return typ, idLen, valueLen, ret, nil
}

// 元素不带字段 ID。除 uint8 零值的特殊标记外，只允许空标记或带值标记。
func decodeElementTag(buf []byte) (Type, uint8, uint8, []byte, error) {
	typ, flag, width, rest, err := DecodeType(buf)
	if err != nil {
		return 0, 0, 0, buf, err
	}
	if (flag == 0 && width != 1) || (flag == 2 && (typ != TUint || width != 1)) {
		return 0, 0, 0, buf, errors.New("hbuf: invalid element tag")
	}
	return typ, flag, width, rest, nil
}

// 扩展块头仅允许无扩展的空标记或带计数的 TInt 标记。
func decodeExtension(buf []byte) (bool, uint8, []byte, error) {
	typ, flag, width, rest, err := DecodeType(buf)
	if err != nil {
		return false, 0, buf, err
	}
	if typ != TInt || flag > 1 || (flag == 0 && width != 1) {
		return false, 0, buf, errors.New("hbuf: invalid extension tag")
	}
	return flag == 1, width, rest, nil
}

func DecodeId(buf []byte, idLen uint8) (id uint16, ret []byte, err error) {
	switch idLen {
	case 0:
		return 0, buf, nil
	case 1:
		if len(buf) < 1 {
			return 0, buf, ErrShortBuffer
		}
		return uint16(buf[0]), buf[1:], nil
	case 2:
		if len(buf) < 2 {
			return 0, buf, ErrShortBuffer
		}
		return uint16(buf[0]) + uint16(buf[1])<<8, buf[2:], nil
	}
	return 0, buf, ErrShortBuffer
}

// 列表每项至少有一个 TAG，映射每对至少两个。先校验再转 int 或分配内存。
func decodeCollectionCount(buf []byte, valueLen uint8, tagsPerItem int) (uint64, []byte, error) {
	count, rest, err := DecodeUint64(buf, valueLen)
	if err != nil {
		return 0, buf, err
	}
	if count > uint64(len(rest)/tagsPerItem) {
		return 0, buf, ErrShortBuffer
	}
	return count, rest, nil
}

func DecodeInt64(buf []byte, valueLen uint8) (int64, []byte, error) {
	if valueLen == 0 || valueLen > 8 || len(buf) < int(valueLen) {
		return 0, buf, ErrShortBuffer
	}
	if valueLen == 1 {
		return int64(int8(buf[0])), buf[1:], nil
	} else if valueLen == 2 {
		return int64(buf[0]) + int64(int8(buf[1]))<<8, buf[2:], nil
	} else if valueLen == 3 {
		return int64(buf[0]) + int64(buf[1])<<8 + int64(int8(buf[2]))<<16, buf[3:], nil
	} else if valueLen == 4 {
		return int64(buf[0]) + int64(buf[1])<<8 + int64(buf[2])<<16 + int64(int8(buf[3]))<<24, buf[4:], nil
	} else if valueLen == 5 {
		return int64(buf[0]) + int64(buf[1])<<8 + int64(buf[2])<<16 + int64(buf[3])<<24 + int64(int8(buf[4]))<<32, buf[5:], nil
	} else if valueLen == 6 {
		return int64(buf[0]) + int64(buf[1])<<8 + int64(buf[2])<<16 + int64(buf[3])<<24 + int64(buf[4])<<32 + int64(int8(buf[5]))<<40, buf[6:], nil
	} else if valueLen == 7 {
		return int64(buf[0]) + int64(buf[1])<<8 + int64(buf[2])<<16 + int64(buf[3])<<24 + int64(buf[4])<<32 + int64(buf[5])<<40 + int64(int8(buf[6]))<<48, buf[7:], nil
	}
	return int64(buf[0]) + int64(buf[1])<<8 + int64(buf[2])<<16 + int64(buf[3])<<24 + int64(buf[4])<<32 + int64(buf[5])<<40 + int64(buf[6])<<48 + int64(int8(buf[7]))<<56, buf[8:], nil
}

func DecodeUint64(buf []byte, valueLen uint8) (uint64, []byte, error) {
	if valueLen == 0 || valueLen > 8 || len(buf) < int(valueLen) {
		return 0, buf, ErrShortBuffer
	}
	if valueLen == 1 {
		return uint64(buf[0]), buf[1:], nil
	} else if valueLen == 2 {
		return uint64(buf[0]) + uint64(buf[1])<<8, buf[2:], nil
	} else if valueLen == 3 {
		return uint64(buf[0]) + uint64(buf[1])<<8 + uint64(buf[2])<<16, buf[3:], nil
	} else if valueLen == 4 {
		return uint64(buf[0]) + uint64(buf[1])<<8 + uint64(buf[2])<<16 + uint64(buf[3])<<24, buf[4:], nil
	} else if valueLen == 5 {
		return uint64(buf[0]) + uint64(buf[1])<<8 + uint64(buf[2])<<16 + uint64(buf[3])<<24 + uint64(buf[4])<<32, buf[5:], nil
	} else if valueLen == 6 {
		return uint64(buf[0]) + uint64(buf[1])<<8 + uint64(buf[2])<<16 + uint64(buf[3])<<24 + uint64(buf[4])<<32 + uint64(buf[5])<<40, buf[6:], nil
	} else if valueLen == 7 {
		return uint64(buf[0]) + uint64(buf[1])<<8 + uint64(buf[2])<<16 + uint64(buf[3])<<24 + uint64(buf[4])<<32 + uint64(buf[5])<<40 + uint64(buf[6])<<48, buf[7:], nil
	}
	return uint64(buf[0]) + uint64(buf[1])<<8 + uint64(buf[2])<<16 + uint64(buf[3])<<24 + uint64(buf[4])<<32 + uint64(buf[5])<<40 + uint64(buf[6])<<48 + uint64(buf[7])<<56, buf[8:], nil
}

// DecodeTime 从 9 字节中安全解包并还原为 time.Time
func DecodeTime(buf []byte) (time.Time, []byte, error) {
	if len(buf) < 9 {
		return time.Time{}, buf, ErrShortBuffer
	}
	low64 := binary.LittleEndian.Uint64(buf[0:8])
	high8 := uint64(buf[8])
	nsec := low64 & 0x3FFFFFFF
	if nsec >= 1_000_000_000 {
		return time.Time{}, buf, errors.New("hbuf: invalid nanoseconds")
	}
	secs := (high8 << 34) | (low64 >> 30)
	return time.Unix(int64(secs), int64(nsec)).In(time.Local), buf[9:], nil
}
