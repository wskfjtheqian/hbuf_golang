package canal

import (
	"encoding/base64"
	"fmt"
	"reflect"
	"strconv"
	"strings"

	"github.com/RoaringBitmap/roaring"
	"github.com/RoaringBitmap/roaring/roaring64"
	pmysql "github.com/pingcap/tidb/pkg/parser/mysql"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hcdc/ddl"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hlog"
)

// columnValueType 把列的值类型分类
func columnValueType(col *ddl.Column) string {
	if typ := BitmapColumnType(col); typ != "" {
		return typ
	}
	return columnTypeName(col)
}

// BitmapColumnType 从列注释标记识别位图类型
func BitmapColumnType(col *ddl.Column) string {
	if col == nil || col.Comment == "" {
		return ""
	}

	if col.Type != ddl.FieldTypeBinary {
		switch col.Args.TypeCode {
		case pmysql.TypeBlob, pmysql.TypeMediumBlob, pmysql.TypeLongBlob:
		default:
			return ""
		}
	}
	switch {
	case strings.Contains(col.Comment, "CustomType=Bitmap64"):
		return "bitmap64"
	case strings.Contains(col.Comment, "CustomType=Bitmap32"):
		return "bitmap32"
	}
	return ""
}

// columnTypeName 把列分类映射为值类型分类
func columnTypeName(col *ddl.Column) string {
	if col == nil {
		return ""
	}
	switch col.Type {
	case ddl.FieldTypeDatetime:
		return "datetime"
	case ddl.FieldTypeTimestamp:
		return "timestamp"
	case ddl.FieldTypeDate:
		return "date"
	case ddl.FieldTypeTime:
		return "time"
	case ddl.FieldTypeNumber, ddl.FieldTypeMediumInt, ddl.FieldTypeFloat, ddl.FieldTypeDecimal:
		return "bigint"
	case ddl.FieldTypeBit:
		return "bit"
	default:
		return "string"
	}
}

// valueToString 处理 nil/ptr/[]byte/string/numeric 等值类型
func valueToString(col *ddl.Column, tableName string, val any) string {
	if val != nil {
		if reflect.TypeOf(val).Kind() == reflect.Ptr {
			rv := reflect.ValueOf(val)
			if rv.IsNil() {
				val = nil
			} else {
				val = rv.Elem().Interface()
			}
		}
	}

	typ := columnValueType(col)
	if typ == "bit" || typ == "string" {
		if val == nil {
			return "\\N"
		}
		switch t := val.(type) {
		case []byte:
			return base64.StdEncoding.EncodeToString(t)
		case string:
			return base64.StdEncoding.EncodeToString([]byte(t))
		}
		return ""
	} else if typ == "bitmap32" || typ == "bitmap64" {
		if val == nil {
			return "\\N"
		}
		if val, ok := val.([]byte); ok {
			return bitmapToString(tableName, col.Name, val, typ == "bitmap32")
		}
		return ""
	} else if typ == "date" || typ == "datetime" || typ == "timestamp" {
		if val == nil {
			return "\\N"
		}
		// 时间值依 binlog 解析配置可能为 []byte 或 string（ParseTime=false 时为 string），两者都做零日期替换。
		if v, ok := val.([]byte); ok {
			return strings.ReplaceAll(string(v), "0000-00-00", "1970-01-01")
		}
		if s, ok := val.(string); ok {
			return strings.ReplaceAll(s, "0000-00-00", "1970-01-01")
		}
		return ""
	} else {
		if val == nil {
			// 数值类列 NULL：空字段也可被 CSV 层解析为 NULL，但 \N 标记更明确。
			return "\\N"
		}
		switch t := val.(type) {
		// decimal 等类型在 go-mysql 行解码时是字符串字节（如 "0.000000"），
		// 直接透传；否则 fmt.Sprint 会把 []byte 输出为 [48 46 48...] 被 Doris 过滤。
		case []byte:
			return string(t)
		case string:
			return t
		case int8:
			return strconv.FormatInt(int64(t), 10)
		case int16:
			return strconv.FormatInt(int64(t), 10)
		case int32:
			return strconv.FormatInt(int64(t), 10)
		case int64:
			return strconv.FormatInt(t, 10)
		case uint8:
			return strconv.FormatInt(int64(t), 10)
		case uint16:
			return strconv.FormatInt(int64(t), 10)
		case uint32:
			return strconv.FormatInt(int64(t), 10)
		case uint64:
			return strconv.FormatUint(t, 10)
		case int:
			return strconv.FormatInt(int64(t), 10)
		case float32:
			return strconv.FormatFloat(float64(t), 'f', -1, 32)
		case float64:
			return strconv.FormatFloat(t, 'f', -1, 64)
		default:
			return fmt.Sprint(val)
		}
	}
}

// bitmapToString Bitmap 类型数据转为逗号分隔的置位索引字符串后 base64
func bitmapToString(tableName string, name string, val []byte, bitmap32 bool) string {
	buffer := make([]byte, 0, 512)
	if bitmap32 {
		bitmap := roaring.NewBitmap()
		if _, err := bitmap.FromUnsafeBytes(val); err != nil {
			hlog.Error(hlog.NewContext(), "bitmap from bytes error: %s.%s %v", tableName, name, err)
			return ""
		}
		for iterator := bitmap.Iterator(); iterator.HasNext(); {
			buffer = append(buffer, strconv.FormatUint(uint64(iterator.Next()), 10)...)
			buffer = append(buffer, ',')
		}
	} else {
		bitmap := roaring64.NewBitmap()
		if _, err := bitmap.FromUnsafeBytes(val); err != nil {
			hlog.Error(hlog.NewContext(), "bitmap from bytes error: %s.%s %v", tableName, name, err)
			return ""
		}
		for iterator := bitmap.Iterator(); iterator.HasNext(); {
			buffer = append(buffer, strconv.FormatUint(iterator.Next(), 10)...)
			buffer = append(buffer, ',')
		}
	}
	if len(buffer) > 0 {
		buffer = buffer[:len(buffer)-1]
	}
	return base64.StdEncoding.EncodeToString(buffer)
}

// rowToStrings 把行值转换为字符串列表
func rowToStrings(table *ddl.Table, values []any) []string {
	row := make([]string, len(table.Columns))

	length := min(len(values), len(table.Columns))
	index := 0
	for ; index < length; index++ {
		row[index] = valueToString(&table.Columns[index], table.Name, values[index])
	}

	for ; index < len(table.Columns); index++ {
		row[index] = valueToString(&table.Columns[index], table.Name, nil)
	}
	return row
}

// columnsToStrings 把列定义转换为字符串列表
func columnsToStrings(table *ddl.Table) []string {
	ret := make([]string, 0, len(table.Columns)*2+1)
	decode := make([]string, 0, len(table.Columns))
	for _, col := range table.Columns {
		t := columnValueType(&col)
		if t == "bitmap32" || t == "bitmap64" {
			ret = append(ret, "`"+col.Name+"_base`")
			decode = append(decode, "`"+col.Name+"`=bitmap_from_string(from_base64(`"+col.Name+"_base`))")
		} else if t == "bit" || t == "string" {
			ret = append(ret, "`"+col.Name+"_base`")
			decode = append(decode, "`"+col.Name+"`=from_base64(`"+col.Name+"_base`)")
		} else {
			ret = append(ret, "`"+col.Name+"`")
		}
	}
	ret = append(ret, "__op")
	ret = append(ret, decode...)
	return ret
}
