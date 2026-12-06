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
func valueToString(col *ddl.Column, tableName string, v any) string {
	if v == nil {
		return "NULL"
	}
	if reflect.TypeOf(v).Kind() == reflect.Ptr {
		v = reflect.ValueOf(v).Elem().Interface()
	}
	if v == nil {
		return "NULL"
	}
	switch t := v.(type) {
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
	case []byte:
		return bytesToString(col, tableName, t)
	case string:
		return bytesToString(col, tableName, []byte(t))
	default:
		return fmt.Sprint(v)
	}
}

// bytesToString 处理 []byte 值：日期/时间类型替换零日期，透传列直通，bitmap 列解为置位索引列表，其余字节类型 base64。
func bytesToString(col *ddl.Column, tableName string, val []byte) string {
	typ := columnValueType(col)
	if typ == "bit" || typ == "string" {
		return base64.StdEncoding.EncodeToString(val)
	} else if typ == "bitmap32" || typ == "bitmap64" {
		return bitmapToString(tableName, col.Name, val, typ == "bitmap32")
	} else if typ == "date" || typ == "datetime" || typ == "timestamp" {
		return strings.ReplaceAll(string(val), "0000-00-00", "1970-01-01")
	}
	return string(val)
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
	var tableName string

	row := make([]string, 0, len(values))
	for i, v := range values {
		row = append(row, valueToString(&table.Columns[i], tableName, v))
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
