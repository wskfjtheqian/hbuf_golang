package ddl

import (
	"github.com/wskfjtheqian/hbuf_golang/pkg/hbuf"
	"reflect"
	"unsafe"
)

var argsDescriptor = hbuf.NewSyncDescriptor(func() hbuf.Descriptor {
	var args Args
	return hbuf.NewDataDescriptor(0, false, reflect.TypeOf(&args), map[uint16]hbuf.Descriptor{}, map[uint16]hbuf.Descriptor{
		1: hbuf.NewUint8Descriptor(unsafe.Offsetof(args.TypeCode), false),
		2: hbuf.NewInt32Descriptor(unsafe.Offsetof(args.Length), true),
		3: hbuf.NewInt32Descriptor(unsafe.Offsetof(args.Scale), true),
		4: hbuf.NewUint32Descriptor(unsafe.Offsetof(args.Flags), false),
		5: hbuf.NewStringDescriptor(unsafe.Offsetof(args.Charset), false),
		6: hbuf.NewStringDescriptor(unsafe.Offsetof(args.Collation), false),
	})
})

// Args Args 保存具体的 MySQL 列类型及其声明参数。
type Args struct {
	TypeCode  uint8  `json:"type_code,omitempty" hbuf:"1"` //
	Length    *int32 `json:"length,omitempty" hbuf:"2"`    //长度或总精度，nil 表示省略。
	Scale     *int32 `json:"scale,omitempty" hbuf:"3"`     //小数位数或小数秒精度，nil 表示省略。
	Flags     uint32 `json:"flags,omitempty" hbuf:"4"`     //
	Charset   string `json:"charset,omitempty" hbuf:"5"`   //
	Collation string `json:"collation,omitempty" hbuf:"6"` //
}

func (g *Args) Descriptors() hbuf.Descriptor {
	return argsDescriptor.Desc()
}

func (g *Args) GetTypeCode() uint8 {
	return g.TypeCode
}

func (g *Args) SetTypeCode(val uint8) {
	g.TypeCode = val
}

// GetLength Get 长度或总精度，nil 表示省略。
func (g *Args) GetLength() int32 {
	if nil == g.Length {
		return int32(0)
	}
	return *g.Length
}

// SetLength Set 长度或总精度，nil 表示省略。
func (g *Args) SetLength(val int32) {
	g.Length = &val
}

// GetScale Get 小数位数或小数秒精度，nil 表示省略。
func (g *Args) GetScale() int32 {
	if nil == g.Scale {
		return int32(0)
	}
	return *g.Scale
}

// SetScale Set 小数位数或小数秒精度，nil 表示省略。
func (g *Args) SetScale(val int32) {
	g.Scale = &val
}

func (g *Args) GetFlags() uint32 {
	return g.Flags
}

func (g *Args) SetFlags(val uint32) {
	g.Flags = val
}

func (g *Args) GetCharset() string {
	return g.Charset
}

func (g *Args) SetCharset(val string) {
	g.Charset = val
}

func (g *Args) GetCollation() string {
	return g.Collation
}

func (g *Args) SetCollation(val string) {
	g.Collation = val
}

var columnDefaultDescriptor = hbuf.NewSyncDescriptor(func() hbuf.Descriptor {
	var columnDefault ColumnDefault
	return hbuf.NewDataDescriptor(0, false, reflect.TypeOf(&columnDefault), map[uint16]hbuf.Descriptor{}, map[uint16]hbuf.Descriptor{
		1: hbuf.NewStringDescriptor(unsafe.Offsetof(columnDefault.Sql), false),
		2: hbuf.NewBoolDescriptor(unsafe.Offsetof(columnDefault.IsExpr), false),
	})
})

// ColumnDefault ColumnDefault 保存 DEFAULT 的 SQL 及其类型。
type ColumnDefault struct {
	Sql    string `json:"sql,omitempty" hbuf:"1"`     //DEFAULT 后的 SQL，包含所需的引号或括号。
	IsExpr bool   `json:"is_expr,omitempty" hbuf:"2"` //是否为函数调用等表达式。
}

func (g *ColumnDefault) Descriptors() hbuf.Descriptor {
	return columnDefaultDescriptor.Desc()
}

// GetSql Get DEFAULT 后的 SQL，包含所需的引号或括号。
func (g *ColumnDefault) GetSql() string {
	return g.Sql
}

// SetSql Set DEFAULT 后的 SQL，包含所需的引号或括号。
func (g *ColumnDefault) SetSql(val string) {
	g.Sql = val
}

// GetIsExpr Get 是否为函数调用等表达式。
func (g *ColumnDefault) GetIsExpr() bool {
	return g.IsExpr
}

// SetIsExpr Set 是否为函数调用等表达式。
func (g *ColumnDefault) SetIsExpr(val bool) {
	g.IsExpr = val
}

var generatedColumnDescriptor = hbuf.NewSyncDescriptor(func() hbuf.Descriptor {
	var generatedColumn GeneratedColumn
	return hbuf.NewDataDescriptor(0, false, reflect.TypeOf(&generatedColumn), map[uint16]hbuf.Descriptor{}, map[uint16]hbuf.Descriptor{
		1: hbuf.NewStringDescriptor(unsafe.Offsetof(generatedColumn.Expr), false),
		2: hbuf.NewBoolDescriptor(unsafe.Offsetof(generatedColumn.Stored), false),
	})
})

// GeneratedColumn GeneratedColumn 保存生成列的表达式和存储方式。
type GeneratedColumn struct {
	Expr   string `json:"expr,omitempty" hbuf:"1"`   //生成列的计算表达式 SQL。
	Stored bool   `json:"stored,omitempty" hbuf:"2"` //true 表示 STORED，false 表示 VIRTUAL。
}

func (g *GeneratedColumn) Descriptors() hbuf.Descriptor {
	return generatedColumnDescriptor.Desc()
}

// GetExpr Get 生成列的计算表达式 SQL。
func (g *GeneratedColumn) GetExpr() string {
	return g.Expr
}

// SetExpr Set 生成列的计算表达式 SQL。
func (g *GeneratedColumn) SetExpr(val string) {
	g.Expr = val
}

// GetStored Get true 表示 STORED，false 表示 VIRTUAL。
func (g *GeneratedColumn) GetStored() bool {
	return g.Stored
}

// SetStored Set true 表示 STORED，false 表示 VIRTUAL。
func (g *GeneratedColumn) SetStored(val bool) {
	g.Stored = val
}

var columnDescriptor = hbuf.NewSyncDescriptor(func() hbuf.Descriptor {
	var column Column
	return hbuf.NewDataDescriptor(0, false, reflect.TypeOf(&column), map[uint16]hbuf.Descriptor{}, map[uint16]hbuf.Descriptor{
		1:  hbuf.NewStringDescriptor(unsafe.Offsetof(column.Name), false),
		2:  hbuf.NewInt32Descriptor(unsafe.Offsetof(column.Type), false),
		3:  hbuf.NewStringDescriptor(unsafe.Offsetof(column.Collation), false),
		4:  hbuf.NewRefDescriptor(&Args{}, unsafe.Offsetof(column.Args), false),
		5:  hbuf.NewStringDescriptor(unsafe.Offsetof(column.Comment), false),
		6:  hbuf.NewBoolDescriptor(unsafe.Offsetof(column.IsAuto), false),
		7:  hbuf.NewBoolDescriptor(unsafe.Offsetof(column.IsUnsigned), false),
		8:  hbuf.NewBoolDescriptor(unsafe.Offsetof(column.Nullable), true),
		9:  hbuf.NewRefDescriptor(&ColumnDefault{}, unsafe.Offsetof(column.DefaultValue), true),
		10: hbuf.NewStringDescriptor(unsafe.Offsetof(column.OnUpdateExpr), true),
		11: hbuf.NewStringDescriptor(unsafe.Offsetof(column.ExplicitCollation), true),
		12: hbuf.NewRefDescriptor(&GeneratedColumn{}, unsafe.Offsetof(column.Generated), true),
		13: hbuf.NewListDescriptor[string](unsafe.Offsetof(column.ExtraClauses), hbuf.NewStringDescriptor(0, false), false),
		14: hbuf.NewListDescriptor[string](unsafe.Offsetof(column.EnumValues), hbuf.NewStringDescriptor(0, false), false),
		15: hbuf.NewListDescriptor[string](unsafe.Offsetof(column.SetValues), hbuf.NewStringDescriptor(0, false), false),
		16: hbuf.NewUint32Descriptor(unsafe.Offsetof(column.FixedSize), false),
		17: hbuf.NewUint32Descriptor(unsafe.Offsetof(column.MaxSize), false),
	})
})

// Column Column 一张表的列定义。
type Column struct {
	Name              string           `json:"name,omitempty" hbuf:"1"`                //列名。
	Type              FieldType        `json:"type,omitempty" hbuf:"2"`                //CDC 解码使用的类型分类。
	Collation         string           `json:"collation,omitempty" hbuf:"3"`           //列的排序规则，可能继承自表。
	Args              Args             `json:"args,omitempty" hbuf:"4"`                //具体的 MySQL 类型及其声明参数。
	Comment           string           `json:"comment,omitempty" hbuf:"5"`             //列注释的原文。
	IsAuto            bool             `json:"is_auto,omitempty" hbuf:"6"`             //是否声明了 AUTO_INCREMENT。
	IsUnsigned        bool             `json:"is_unsigned,omitempty" hbuf:"7"`         //是否为无符号类型，ZEROFILL 隐含 UNSIGNED。
	Nullable          *bool            `json:"nullable,omitempty" hbuf:"8"`            //true 表示 NULL，false 表示 NOT NULL，nil 表示未声明。
	DefaultValue      *ColumnDefault   `json:"default_value,omitempty" hbuf:"9"`       //默认值，nil 表示未声明 DEFAULT。
	OnUpdateExpr      *string          `json:"on_update_expr,omitempty" hbuf:"10"`     //ON UPDATE 表达式，nil 表示未声明。
	ExplicitCollation *string          `json:"explicit_collation,omitempty" hbuf:"11"` //列定义中声明的 COLLATE 值，nil 表示未声明。
	Generated         *GeneratedColumn `json:"generated,omitempty" hbuf:"12"`          //生成列定义，nil 表示未声明。
	ExtraClauses      []string         `json:"extra_clauses,omitempty" hbuf:"13"`      //列级键、约束及其他尚无专用字段的子句。
	EnumValues        []string         `json:"enum_values,omitempty" hbuf:"14"`        //ENUM 的可选值，按声明顺序排列。
	SetValues         []string         `json:"set_values,omitempty" hbuf:"15"`         //SET 的可选成员，按声明顺序排列。
	FixedSize         uint32           `json:"fixed_size,omitempty" hbuf:"16"`         //定长 CHAR 的字符数或 BINARY 的字节数。
	MaxSize           uint32           `json:"max_size,omitempty" hbuf:"17"`           //CHAR、VARCHAR 的最大字符数或 BINARY、VARBINARY 的最大字节数。
}

func (g *Column) Descriptors() hbuf.Descriptor {
	return columnDescriptor.Desc()
}

// GetName Get 列名。
func (g *Column) GetName() string {
	return g.Name
}

// SetName Set 列名。
func (g *Column) SetName(val string) {
	g.Name = val
}

// GetType Get CDC 解码使用的类型分类。
func (g *Column) GetType() FieldType {
	return g.Type
}

// SetType Set CDC 解码使用的类型分类。
func (g *Column) SetType(val FieldType) {
	g.Type = val
}

// GetCollation Get 列的排序规则，可能继承自表。
func (g *Column) GetCollation() string {
	return g.Collation
}

// SetCollation Set 列的排序规则，可能继承自表。
func (g *Column) SetCollation(val string) {
	g.Collation = val
}

// GetArgs Get 具体的 MySQL 类型及其声明参数。
func (g *Column) GetArgs() Args {
	return g.Args
}

// SetArgs Set 具体的 MySQL 类型及其声明参数。
func (g *Column) SetArgs(val Args) {
	g.Args = val
}

// GetComment Get 列注释的原文。
func (g *Column) GetComment() string {
	return g.Comment
}

// SetComment Set 列注释的原文。
func (g *Column) SetComment(val string) {
	g.Comment = val
}

// GetIsAuto Get 是否声明了 AUTO_INCREMENT。
func (g *Column) GetIsAuto() bool {
	return g.IsAuto
}

// SetIsAuto Set 是否声明了 AUTO_INCREMENT。
func (g *Column) SetIsAuto(val bool) {
	g.IsAuto = val
}

// GetIsUnsigned Get 是否为无符号类型，ZEROFILL 隐含 UNSIGNED。
func (g *Column) GetIsUnsigned() bool {
	return g.IsUnsigned
}

// SetIsUnsigned Set 是否为无符号类型，ZEROFILL 隐含 UNSIGNED。
func (g *Column) SetIsUnsigned(val bool) {
	g.IsUnsigned = val
}

// GetNullable Get true 表示 NULL，false 表示 NOT NULL，nil 表示未声明。
func (g *Column) GetNullable() bool {
	if nil == g.Nullable {
		return false
	}
	return *g.Nullable
}

// SetNullable Set true 表示 NULL，false 表示 NOT NULL，nil 表示未声明。
func (g *Column) SetNullable(val bool) {
	g.Nullable = &val
}

// GetDefaultValue Get 默认值，nil 表示未声明 DEFAULT。
func (g *Column) GetDefaultValue() ColumnDefault {
	if nil == g.DefaultValue {
		return ColumnDefault{}
	}
	return *g.DefaultValue
}

// SetDefaultValue Set 默认值，nil 表示未声明 DEFAULT。
func (g *Column) SetDefaultValue(val ColumnDefault) {
	g.DefaultValue = &val
}

// GetOnUpdateExpr Get ON UPDATE 表达式，nil 表示未声明。
func (g *Column) GetOnUpdateExpr() string {
	if nil == g.OnUpdateExpr {
		return ""
	}
	return *g.OnUpdateExpr
}

// SetOnUpdateExpr Set ON UPDATE 表达式，nil 表示未声明。
func (g *Column) SetOnUpdateExpr(val string) {
	g.OnUpdateExpr = &val
}

// GetExplicitCollation Get 列定义中声明的 COLLATE 值，nil 表示未声明。
func (g *Column) GetExplicitCollation() string {
	if nil == g.ExplicitCollation {
		return ""
	}
	return *g.ExplicitCollation
}

// SetExplicitCollation Set 列定义中声明的 COLLATE 值，nil 表示未声明。
func (g *Column) SetExplicitCollation(val string) {
	g.ExplicitCollation = &val
}

// GetGenerated Get 生成列定义，nil 表示未声明。
func (g *Column) GetGenerated() GeneratedColumn {
	if nil == g.Generated {
		return GeneratedColumn{}
	}
	return *g.Generated
}

// SetGenerated Set 生成列定义，nil 表示未声明。
func (g *Column) SetGenerated(val GeneratedColumn) {
	g.Generated = &val
}

// GetExtraClauses Get 列级键、约束及其他尚无专用字段的子句。
func (g *Column) GetExtraClauses() []string {
	return g.ExtraClauses
}

// SetExtraClauses Set 列级键、约束及其他尚无专用字段的子句。
func (g *Column) SetExtraClauses(val []string) {
	g.ExtraClauses = val
}

// GetEnumValues Get ENUM 的可选值，按声明顺序排列。
func (g *Column) GetEnumValues() []string {
	return g.EnumValues
}

// SetEnumValues Set ENUM 的可选值，按声明顺序排列。
func (g *Column) SetEnumValues(val []string) {
	g.EnumValues = val
}

// GetSetValues Get SET 的可选成员，按声明顺序排列。
func (g *Column) GetSetValues() []string {
	return g.SetValues
}

// SetSetValues Set SET 的可选成员，按声明顺序排列。
func (g *Column) SetSetValues(val []string) {
	g.SetValues = val
}

// GetFixedSize Get 定长 CHAR 的字符数或 BINARY 的字节数。
func (g *Column) GetFixedSize() uint32 {
	return g.FixedSize
}

// SetFixedSize Set 定长 CHAR 的字符数或 BINARY 的字节数。
func (g *Column) SetFixedSize(val uint32) {
	g.FixedSize = val
}

// GetMaxSize Get CHAR、VARCHAR 的最大字符数或 BINARY、VARBINARY 的最大字节数。
func (g *Column) GetMaxSize() uint32 {
	return g.MaxSize
}

// SetMaxSize Set CHAR、VARCHAR 的最大字符数或 BINARY、VARBINARY 的最大字节数。
func (g *Column) SetMaxSize(val uint32) {
	g.MaxSize = val
}

var indexDescriptor = hbuf.NewSyncDescriptor(func() hbuf.Descriptor {
	var index Index
	return hbuf.NewDataDescriptor(0, false, reflect.TypeOf(&index), map[uint16]hbuf.Descriptor{}, map[uint16]hbuf.Descriptor{
		1: hbuf.NewStringDescriptor(unsafe.Offsetof(index.Name), false),
		2: hbuf.NewListDescriptor[string](unsafe.Offsetof(index.Columns), hbuf.NewStringDescriptor(0, false), false),
		3: hbuf.NewListDescriptor[uint64](unsafe.Offsetof(index.Cardinality), hbuf.NewUint64Descriptor(0, false), false),
		4: hbuf.NewUint64Descriptor(unsafe.Offsetof(index.NoneUnique), false),
		5: hbuf.NewBoolDescriptor(unsafe.Offsetof(index.Visible), false),
		6: hbuf.NewStringDescriptor(unsafe.Offsetof(index.Definition), false),
		7: hbuf.NewBoolDescriptor(unsafe.Offsetof(index.Inline), false),
	})
})

// Index Index 一张表的索引定义。
type Index struct {
	Name        string   `json:"name,omitempty" hbuf:"1"`        //
	Columns     []string `json:"columns,omitempty" hbuf:"2"`     //
	Cardinality []uint64 `json:"cardinality,omitempty" hbuf:"3"` //
	NoneUnique  uint64   `json:"none_unique,omitempty" hbuf:"4"` //
	Visible     bool     `json:"visible,omitempty" hbuf:"5"`     //
	Definition  string   `json:"definition,omitempty" hbuf:"6"`  //AST 还原的索引子句，保留前缀、表达式和索引选项。
	Inline      bool     `json:"inline,omitempty" hbuf:"7"`      //索引已包含在列定义中。
}

func (g *Index) Descriptors() hbuf.Descriptor {
	return indexDescriptor.Desc()
}

func (g *Index) GetName() string {
	return g.Name
}

func (g *Index) SetName(val string) {
	g.Name = val
}

func (g *Index) GetColumns() []string {
	return g.Columns
}

func (g *Index) SetColumns(val []string) {
	g.Columns = val
}

func (g *Index) GetCardinality() []uint64 {
	return g.Cardinality
}

func (g *Index) SetCardinality(val []uint64) {
	g.Cardinality = val
}

func (g *Index) GetNoneUnique() uint64 {
	return g.NoneUnique
}

func (g *Index) SetNoneUnique(val uint64) {
	g.NoneUnique = val
}

func (g *Index) GetVisible() bool {
	return g.Visible
}

func (g *Index) SetVisible(val bool) {
	g.Visible = val
}

// GetDefinition Get AST 还原的索引子句，保留前缀、表达式和索引选项。
func (g *Index) GetDefinition() string {
	return g.Definition
}

// SetDefinition Set AST 还原的索引子句，保留前缀、表达式和索引选项。
func (g *Index) SetDefinition(val string) {
	g.Definition = val
}

// GetInline Get 索引已包含在列定义中。
func (g *Index) GetInline() bool {
	return g.Inline
}

// SetInline Set 索引已包含在列定义中。
func (g *Index) SetInline(val bool) {
	g.Inline = val
}

var partitionDescriptor = hbuf.NewSyncDescriptor(func() hbuf.Descriptor {
	var partition Partition
	return hbuf.NewDataDescriptor(0, false, reflect.TypeOf(&partition), map[uint16]hbuf.Descriptor{}, map[uint16]hbuf.Descriptor{
		1: hbuf.NewStringDescriptor(unsafe.Offsetof(partition.Method), false),
		2: hbuf.NewStringDescriptor(unsafe.Offsetof(partition.Expression), false),
		3: hbuf.NewUint64Descriptor(unsafe.Offsetof(partition.Num), false),
		4: hbuf.NewListDescriptor[string](unsafe.Offsetof(partition.Definitions), hbuf.NewStringDescriptor(0, false), false),
		5: hbuf.NewStringDescriptor(unsafe.Offsetof(partition.Definition), false),
	})
})

// Partition PartitionInfo 一张表的分区结构，可还原为完整可执行的 PARTITION BY 子句。
type Partition struct {
	Method      string   `json:"method,omitempty" hbuf:"1"`      //分区方法：RANGE/LIST/HASH/KEY；COLUMNS 语法带后缀（如 "RANGE COLUMNS"）。
	Expression  string   `json:"expression,omitempty" hbuf:"2"`  //分区表达式 SQL 文本（如 unix_timestamp(`create_time`)）；COLUMNS 语法为列名列表（如 `a`, `b`）。
	Num         uint64   `json:"num,omitempty" hbuf:"3"`         //HASH/KEY 分区的 PARTITIONS N 数量；0 表示未指定。
	Definitions []string `json:"definitions,omitempty" hbuf:"4"` //各分区定义的 SQL 文本（含分区名与 VALUES 边界），按定义顺序。
	Definition  string   `json:"definition,omitempty" hbuf:"5"`  //AST 还原的完整分区子句，保留分区算法和子分区。
}

func (g *Partition) Descriptors() hbuf.Descriptor {
	return partitionDescriptor.Desc()
}

// GetMethod Get 分区方法：RANGE/LIST/HASH/KEY；COLUMNS 语法带后缀（如 "RANGE COLUMNS"）。
func (g *Partition) GetMethod() string {
	return g.Method
}

// SetMethod Set 分区方法：RANGE/LIST/HASH/KEY；COLUMNS 语法带后缀（如 "RANGE COLUMNS"）。
func (g *Partition) SetMethod(val string) {
	g.Method = val
}

// GetExpression Get 分区表达式 SQL 文本（如 unix_timestamp(`create_time`)）；COLUMNS 语法为列名列表（如 `a`, `b`）。
func (g *Partition) GetExpression() string {
	return g.Expression
}

// SetExpression Set 分区表达式 SQL 文本（如 unix_timestamp(`create_time`)）；COLUMNS 语法为列名列表（如 `a`, `b`）。
func (g *Partition) SetExpression(val string) {
	g.Expression = val
}

// GetNum Get HASH/KEY 分区的 PARTITIONS N 数量；0 表示未指定。
func (g *Partition) GetNum() uint64 {
	return g.Num
}

// SetNum Set HASH/KEY 分区的 PARTITIONS N 数量；0 表示未指定。
func (g *Partition) SetNum(val uint64) {
	g.Num = val
}

// GetDefinitions Get 各分区定义的 SQL 文本（含分区名与 VALUES 边界），按定义顺序。
func (g *Partition) GetDefinitions() []string {
	return g.Definitions
}

// SetDefinitions Set 各分区定义的 SQL 文本（含分区名与 VALUES 边界），按定义顺序。
func (g *Partition) SetDefinitions(val []string) {
	g.Definitions = val
}

// GetDefinition Get AST 还原的完整分区子句，保留分区算法和子分区。
func (g *Partition) GetDefinition() string {
	return g.Definition
}

// SetDefinition Set AST 还原的完整分区子句，保留分区算法和子分区。
func (g *Partition) SetDefinition(val string) {
	g.Definition = val
}

var tableDescriptor = hbuf.NewSyncDescriptor(func() hbuf.Descriptor {
	var table Table
	return hbuf.NewDataDescriptor(0, false, reflect.TypeOf(&table), map[uint16]hbuf.Descriptor{}, map[uint16]hbuf.Descriptor{
		1: hbuf.NewStringDescriptor(unsafe.Offsetof(table.Name), false),
		2: hbuf.NewListDescriptor[Column](unsafe.Offsetof(table.Columns), hbuf.NewRefDescriptor(&Column{}, 0, false), false),
		3: hbuf.NewListDescriptor[Index](unsafe.Offsetof(table.Indexes), hbuf.NewRefDescriptor(&Index{}, 0, false), false),
		4: hbuf.NewListDescriptor[string](unsafe.Offsetof(table.Constraints), hbuf.NewStringDescriptor(0, false), false),
		5: hbuf.NewListDescriptor[string](unsafe.Offsetof(table.Options), hbuf.NewStringDescriptor(0, false), false),
		6: hbuf.NewRefDescriptor(&Partition{}, unsafe.Offsetof(table.Partition), true),
		7: hbuf.NewListDescriptor[int32](unsafe.Offsetof(table.PkColumns), hbuf.NewInt32Descriptor(0, false), false),
		8: hbuf.NewListDescriptor[int32](unsafe.Offsetof(table.UnsignedColumns), hbuf.NewInt32Descriptor(0, false), false),
		9: hbuf.NewStringDescriptor(unsafe.Offsetof(table.CreateSql), false),
	})
})

// Table Table 一张表的完整结构，可直接序列化供消费端重建。
type Table struct {
	Name            string     `json:"name,omitempty" hbuf:"1"`             //
	Columns         []Column   `json:"columns,omitempty" hbuf:"2"`          //
	Indexes         []Index    `json:"indexes,omitempty" hbuf:"3"`          //
	Constraints     []string   `json:"constraints,omitempty" hbuf:"4"`      //外键、检查等表级约束的 SQL。
	Options         []string   `json:"options,omitempty" hbuf:"5"`          //引擎、默认字符集等表选项的 SQL。
	Partition       *Partition `json:"partition,omitempty" hbuf:"6"`        //
	PkColumns       []int32    `json:"pk_columns,omitempty" hbuf:"7"`       //主键列的列偏移。
	UnsignedColumns []int32    `json:"unsigned_columns,omitempty" hbuf:"8"` //无符号列的列偏移。
	CreateSql       string     `json:"create_sql,omitempty" hbuf:"9"`       //完整的表定义 SQL。
}

func (g *Table) Descriptors() hbuf.Descriptor {
	return tableDescriptor.Desc()
}

func (g *Table) GetName() string {
	return g.Name
}

func (g *Table) SetName(val string) {
	g.Name = val
}

func (g *Table) GetColumns() []Column {
	return g.Columns
}

func (g *Table) SetColumns(val []Column) {
	g.Columns = val
}

func (g *Table) GetIndexes() []Index {
	return g.Indexes
}

func (g *Table) SetIndexes(val []Index) {
	g.Indexes = val
}

// GetConstraints Get 外键、检查等表级约束的 SQL。
func (g *Table) GetConstraints() []string {
	return g.Constraints
}

// SetConstraints Set 外键、检查等表级约束的 SQL。
func (g *Table) SetConstraints(val []string) {
	g.Constraints = val
}

// GetOptions Get 引擎、默认字符集等表选项的 SQL。
func (g *Table) GetOptions() []string {
	return g.Options
}

// SetOptions Set 引擎、默认字符集等表选项的 SQL。
func (g *Table) SetOptions(val []string) {
	g.Options = val
}

func (g *Table) GetPartition() Partition {
	if nil == g.Partition {
		return Partition{}
	}
	return *g.Partition
}

func (g *Table) SetPartition(val Partition) {
	g.Partition = &val
}

// GetPkColumns Get 主键列的列偏移。
func (g *Table) GetPkColumns() []int32 {
	return g.PkColumns
}

// SetPkColumns Set 主键列的列偏移。
func (g *Table) SetPkColumns(val []int32) {
	g.PkColumns = val
}

// GetUnsignedColumns Get 无符号列的列偏移。
func (g *Table) GetUnsignedColumns() []int32 {
	return g.UnsignedColumns
}

// SetUnsignedColumns Set 无符号列的列偏移。
func (g *Table) SetUnsignedColumns(val []int32) {
	g.UnsignedColumns = val
}

// GetCreateSql Get 完整的表定义 SQL。
func (g *Table) GetCreateSql() string {
	return g.CreateSql
}

// SetCreateSql Set 完整的表定义 SQL。
func (g *Table) SetCreateSql(val string) {
	g.CreateSql = val
}

var schemaDescriptor = hbuf.NewSyncDescriptor(func() hbuf.Descriptor {
	var schema Schema
	return hbuf.NewDataDescriptor(0, false, reflect.TypeOf(&schema), map[uint16]hbuf.Descriptor{}, map[uint16]hbuf.Descriptor{
		1: hbuf.NewStringDescriptor(unsafe.Offsetof(schema.Name), false),
		2: hbuf.NewListDescriptor[*Table](unsafe.Offsetof(schema.Table), hbuf.NewRefDescriptor(&Table{}, 0, true), false),
		3: hbuf.NewMapDescriptor[string, *Table](unsafe.Offsetof(schema.Map), hbuf.NewStringDescriptor(0, false), hbuf.NewRefDescriptor(&Table{}, 0, true), false),
	})
})

// Schema Schema 一个数据库的结构，包含多张表。
type Schema struct {
	Name  string            `json:"name,omitempty" hbuf:"1"`  //
	Table []*Table          `json:"table,omitempty" hbuf:"2"` //
	Map   map[string]*Table `json:"map,omitempty" hbuf:"3"`   //
}

func (g *Schema) Descriptors() hbuf.Descriptor {
	return schemaDescriptor.Desc()
}

func (g *Schema) GetName() string {
	return g.Name
}

func (g *Schema) SetName(val string) {
	g.Name = val
}

func (g *Schema) GetTable() []*Table {
	return g.Table
}

func (g *Schema) SetTable(val []*Table) {
	g.Table = val
}

func (g *Schema) GetMap() map[string]*Table {
	return g.Map
}

func (g *Schema) SetMap(val map[string]*Table) {
	g.Map = val
}

var databaseDescriptor = hbuf.NewSyncDescriptor(func() hbuf.Descriptor {
	var database Database
	return hbuf.NewDataDescriptor(0, false, reflect.TypeOf(&database), map[uint16]hbuf.Descriptor{}, map[uint16]hbuf.Descriptor{
		2: hbuf.NewListDescriptor[*Schema](unsafe.Offsetof(database.Schema), hbuf.NewRefDescriptor(&Schema{}, 0, true), false),
		1: hbuf.NewMapDescriptor[string, *Schema](unsafe.Offsetof(database.Map), hbuf.NewStringDescriptor(0, false), hbuf.NewRefDescriptor(&Schema{}, 0, true), false),
	})
})

// Database Database
type Database struct {
	Schema []*Schema          `json:"schema,omitempty" hbuf:"2"` //
	Map    map[string]*Schema `json:"map,omitempty" hbuf:"1"`    //
}

func (g *Database) Descriptors() hbuf.Descriptor {
	return databaseDescriptor.Desc()
}

func (g *Database) GetSchema() []*Schema {
	return g.Schema
}

func (g *Database) SetSchema(val []*Schema) {
	g.Schema = val
}

func (g *Database) GetMap() map[string]*Schema {
	return g.Map
}

func (g *Database) SetMap(val map[string]*Schema) {
	g.Map = val
}

var fileDescriptor = hbuf.NewSyncDescriptor(func() hbuf.Descriptor {
	var file File
	return hbuf.NewDataDescriptor(0, false, reflect.TypeOf(&file), map[uint16]hbuf.Descriptor{}, map[uint16]hbuf.Descriptor{
		1: hbuf.NewStringDescriptor(unsafe.Offsetof(file.StartGtid), false),
		2: hbuf.NewListDescriptor[Row](unsafe.Offsetof(file.Rows), hbuf.NewRefDescriptor(&Row{}, 0, false), false),
	})
})

type File struct {
	StartGtid string `json:"start_gtid,omitempty" hbuf:"1"` //
	Rows      []Row  `json:"rows,omitempty" hbuf:"2"`       //
}

func (g *File) Descriptors() hbuf.Descriptor {
	return fileDescriptor.Desc()
}

func (g *File) GetStartGtid() string {
	return g.StartGtid
}

func (g *File) SetStartGtid(val string) {
	g.StartGtid = val
}

func (g *File) GetRows() []Row {
	return g.Rows
}

func (g *File) SetRows(val []Row) {
	g.Rows = val
}

var rowDescriptor = hbuf.NewSyncDescriptor(func() hbuf.Descriptor {
	var row Row
	return hbuf.NewDataDescriptor(0, false, reflect.TypeOf(&row), map[uint16]hbuf.Descriptor{}, map[uint16]hbuf.Descriptor{
		1:  hbuf.NewInt32Descriptor(unsafe.Offsetof(row.Action), false),
		2:  hbuf.NewStringDescriptor(unsafe.Offsetof(row.SchemaName), false),
		3:  hbuf.NewRefDescriptor(&RenameTable{}, unsafe.Offsetof(row.RenameTable), true),
		4:  hbuf.NewRefDescriptor(&PosSynced{}, unsafe.Offsetof(row.PosSynced), true),
		5:  hbuf.NewRefDescriptor(&Truncate{}, unsafe.Offsetof(row.Truncate), true),
		6:  hbuf.NewRefDescriptor(&AlterTable{}, unsafe.Offsetof(row.AlterTable), true),
		7:  hbuf.NewRefDescriptor(&Table{}, unsafe.Offsetof(row.CreateTable), true),
		8:  hbuf.NewRefDescriptor(&Insert{}, unsafe.Offsetof(row.Insert), true),
		9:  hbuf.NewRefDescriptor(&Update{}, unsafe.Offsetof(row.Update), true),
		10: hbuf.NewRefDescriptor(&Delete{}, unsafe.Offsetof(row.Delete), true),
		11: hbuf.NewRefDescriptor(&DropTable{}, unsafe.Offsetof(row.DropTable), true),
		12: hbuf.NewRefDescriptor(&DropIndex{}, unsafe.Offsetof(row.DropIndex), true),
	})
})

type Row struct {
	Action      Action       `json:"action,omitempty" hbuf:"1"`       //
	SchemaName  string       `json:"schema_name,omitempty" hbuf:"2"`  //
	RenameTable *RenameTable `json:"rename_table,omitempty" hbuf:"3"` //
	PosSynced   *PosSynced   `json:"pos_synced,omitempty" hbuf:"4"`   //
	Truncate    *Truncate    `json:"truncate,omitempty" hbuf:"5"`     //
	AlterTable  *AlterTable  `json:"alter_table,omitempty" hbuf:"6"`  //
	CreateTable *Table       `json:"create_table,omitempty" hbuf:"7"` //
	Insert      *Insert      `json:"insert,omitempty" hbuf:"8"`       //
	Update      *Update      `json:"update,omitempty" hbuf:"9"`       //
	Delete      *Delete      `json:"delete,omitempty" hbuf:"10"`      //
	DropTable   *DropTable   `json:"drop_table,omitempty" hbuf:"11"`  //
	DropIndex   *DropIndex   `json:"drop_index,omitempty" hbuf:"12"`  //
}

func (g *Row) Descriptors() hbuf.Descriptor {
	return rowDescriptor.Desc()
}

func (g *Row) GetAction() Action {
	return g.Action
}

func (g *Row) SetAction(val Action) {
	g.Action = val
}

func (g *Row) GetSchemaName() string {
	return g.SchemaName
}

func (g *Row) SetSchemaName(val string) {
	g.SchemaName = val
}

func (g *Row) GetRenameTable() RenameTable {
	if nil == g.RenameTable {
		return RenameTable{}
	}
	return *g.RenameTable
}

func (g *Row) SetRenameTable(val RenameTable) {
	g.RenameTable = &val
}

func (g *Row) GetPosSynced() PosSynced {
	if nil == g.PosSynced {
		return PosSynced{}
	}
	return *g.PosSynced
}

func (g *Row) SetPosSynced(val PosSynced) {
	g.PosSynced = &val
}

func (g *Row) GetTruncate() Truncate {
	if nil == g.Truncate {
		return Truncate{}
	}
	return *g.Truncate
}

func (g *Row) SetTruncate(val Truncate) {
	g.Truncate = &val
}

func (g *Row) GetAlterTable() AlterTable {
	if nil == g.AlterTable {
		return AlterTable{}
	}
	return *g.AlterTable
}

func (g *Row) SetAlterTable(val AlterTable) {
	g.AlterTable = &val
}

func (g *Row) GetCreateTable() Table {
	if nil == g.CreateTable {
		return Table{}
	}
	return *g.CreateTable
}

func (g *Row) SetCreateTable(val Table) {
	g.CreateTable = &val
}

func (g *Row) GetInsert() Insert {
	if nil == g.Insert {
		return Insert{}
	}
	return *g.Insert
}

func (g *Row) SetInsert(val Insert) {
	g.Insert = &val
}

func (g *Row) GetUpdate() Update {
	if nil == g.Update {
		return Update{}
	}
	return *g.Update
}

func (g *Row) SetUpdate(val Update) {
	g.Update = &val
}

func (g *Row) GetDelete() Delete {
	if nil == g.Delete {
		return Delete{}
	}
	return *g.Delete
}

func (g *Row) SetDelete(val Delete) {
	g.Delete = &val
}

func (g *Row) GetDropTable() DropTable {
	if nil == g.DropTable {
		return DropTable{}
	}
	return *g.DropTable
}

func (g *Row) SetDropTable(val DropTable) {
	g.DropTable = &val
}

func (g *Row) GetDropIndex() DropIndex {
	if nil == g.DropIndex {
		return DropIndex{}
	}
	return *g.DropIndex
}

func (g *Row) SetDropIndex(val DropIndex) {
	g.DropIndex = &val
}

var rowsDescriptor = hbuf.NewSyncDescriptor(func() hbuf.Descriptor {
	var rows Rows
	return hbuf.NewDataDescriptor(0, false, reflect.TypeOf(&rows), map[uint16]hbuf.Descriptor{}, map[uint16]hbuf.Descriptor{
		1: hbuf.NewListDescriptor[string](unsafe.Offsetof(rows.Rows), hbuf.NewStringDescriptor(0, false), false),
	})
})

type Rows struct {
	Rows []string `json:"rows,omitempty" hbuf:"1"` //
}

func (g *Rows) Descriptors() hbuf.Descriptor {
	return rowsDescriptor.Desc()
}

func (g *Rows) GetRows() []string {
	return g.Rows
}

func (g *Rows) SetRows(val []string) {
	g.Rows = val
}

var updateRowsDescriptor = hbuf.NewSyncDescriptor(func() hbuf.Descriptor {
	var updateRows UpdateRows
	return hbuf.NewDataDescriptor(0, false, reflect.TypeOf(&updateRows), map[uint16]hbuf.Descriptor{}, map[uint16]hbuf.Descriptor{
		1: hbuf.NewListDescriptor[string](unsafe.Offsetof(updateRows.OldRows), hbuf.NewStringDescriptor(0, false), false),
		2: hbuf.NewListDescriptor[string](unsafe.Offsetof(updateRows.NewRows), hbuf.NewStringDescriptor(0, false), false),
	})
})

type UpdateRows struct {
	OldRows []string `json:"old_rows,omitempty" hbuf:"1"` //
	NewRows []string `json:"new_rows,omitempty" hbuf:"2"` //
}

func (g *UpdateRows) Descriptors() hbuf.Descriptor {
	return updateRowsDescriptor.Desc()
}

func (g *UpdateRows) GetOldRows() []string {
	return g.OldRows
}

func (g *UpdateRows) SetOldRows(val []string) {
	g.OldRows = val
}

func (g *UpdateRows) GetNewRows() []string {
	return g.NewRows
}

func (g *UpdateRows) SetNewRows(val []string) {
	g.NewRows = val
}

var updateDescriptor = hbuf.NewSyncDescriptor(func() hbuf.Descriptor {
	var update Update
	return hbuf.NewDataDescriptor(0, false, reflect.TypeOf(&update), map[uint16]hbuf.Descriptor{}, map[uint16]hbuf.Descriptor{
		1: hbuf.NewStringDescriptor(unsafe.Offsetof(update.TableName), false),
		2: hbuf.NewListDescriptor[string](unsafe.Offsetof(update.Columns), hbuf.NewStringDescriptor(0, false), false),
		3: hbuf.NewListDescriptor[UpdateRows](unsafe.Offsetof(update.Rows), hbuf.NewRefDescriptor(&UpdateRows{}, 0, false), false),
	})
})

type Update struct {
	TableName string       `json:"table_name,omitempty" hbuf:"1"` //
	Columns   []string     `json:"columns,omitempty" hbuf:"2"`    //
	Rows      []UpdateRows `json:"rows,omitempty" hbuf:"3"`       //
}

func (g *Update) Descriptors() hbuf.Descriptor {
	return updateDescriptor.Desc()
}

func (g *Update) GetTableName() string {
	return g.TableName
}

func (g *Update) SetTableName(val string) {
	g.TableName = val
}

func (g *Update) GetColumns() []string {
	return g.Columns
}

func (g *Update) SetColumns(val []string) {
	g.Columns = val
}

func (g *Update) GetRows() []UpdateRows {
	return g.Rows
}

func (g *Update) SetRows(val []UpdateRows) {
	g.Rows = val
}

var insertDescriptor = hbuf.NewSyncDescriptor(func() hbuf.Descriptor {
	var insert Insert
	return hbuf.NewDataDescriptor(0, false, reflect.TypeOf(&insert), map[uint16]hbuf.Descriptor{}, map[uint16]hbuf.Descriptor{
		1: hbuf.NewStringDescriptor(unsafe.Offsetof(insert.TableName), false),
		2: hbuf.NewListDescriptor[string](unsafe.Offsetof(insert.Columns), hbuf.NewStringDescriptor(0, false), false),
		3: hbuf.NewListDescriptor[Rows](unsafe.Offsetof(insert.Rows), hbuf.NewRefDescriptor(&Rows{}, 0, false), false),
	})
})

type Insert struct {
	TableName string   `json:"table_name,omitempty" hbuf:"1"` //
	Columns   []string `json:"columns,omitempty" hbuf:"2"`    //
	Rows      []Rows   `json:"rows,omitempty" hbuf:"3"`       //
}

func (g *Insert) Descriptors() hbuf.Descriptor {
	return insertDescriptor.Desc()
}

func (g *Insert) GetTableName() string {
	return g.TableName
}

func (g *Insert) SetTableName(val string) {
	g.TableName = val
}

func (g *Insert) GetColumns() []string {
	return g.Columns
}

func (g *Insert) SetColumns(val []string) {
	g.Columns = val
}

func (g *Insert) GetRows() []Rows {
	return g.Rows
}

func (g *Insert) SetRows(val []Rows) {
	g.Rows = val
}

var deleteDescriptor = hbuf.NewSyncDescriptor(func() hbuf.Descriptor {
	var delete Delete
	return hbuf.NewDataDescriptor(0, false, reflect.TypeOf(&delete), map[uint16]hbuf.Descriptor{}, map[uint16]hbuf.Descriptor{
		1: hbuf.NewStringDescriptor(unsafe.Offsetof(delete.TableName), false),
		2: hbuf.NewListDescriptor[string](unsafe.Offsetof(delete.Columns), hbuf.NewStringDescriptor(0, false), false),
		3: hbuf.NewListDescriptor[Rows](unsafe.Offsetof(delete.Rows), hbuf.NewRefDescriptor(&Rows{}, 0, false), false),
	})
})

type Delete struct {
	TableName string   `json:"table_name,omitempty" hbuf:"1"` //
	Columns   []string `json:"columns,omitempty" hbuf:"2"`    //
	Rows      []Rows   `json:"rows,omitempty" hbuf:"3"`       //
}

func (g *Delete) Descriptors() hbuf.Descriptor {
	return deleteDescriptor.Desc()
}

func (g *Delete) GetTableName() string {
	return g.TableName
}

func (g *Delete) SetTableName(val string) {
	g.TableName = val
}

func (g *Delete) GetColumns() []string {
	return g.Columns
}

func (g *Delete) SetColumns(val []string) {
	g.Columns = val
}

func (g *Delete) GetRows() []Rows {
	return g.Rows
}

func (g *Delete) SetRows(val []Rows) {
	g.Rows = val
}

var dropTableDescriptor = hbuf.NewSyncDescriptor(func() hbuf.Descriptor {
	var dropTable DropTable
	return hbuf.NewDataDescriptor(0, false, reflect.TypeOf(&dropTable), map[uint16]hbuf.Descriptor{}, map[uint16]hbuf.Descriptor{
		1: hbuf.NewStringDescriptor(unsafe.Offsetof(dropTable.TableName), false),
	})
})

type DropTable struct {
	TableName string `json:"table_name,omitempty" hbuf:"1"` //
}

func (g *DropTable) Descriptors() hbuf.Descriptor {
	return dropTableDescriptor.Desc()
}

func (g *DropTable) GetTableName() string {
	return g.TableName
}

func (g *DropTable) SetTableName(val string) {
	g.TableName = val
}

var dropIndexDescriptor = hbuf.NewSyncDescriptor(func() hbuf.Descriptor {
	var dropIndex DropIndex
	return hbuf.NewDataDescriptor(0, false, reflect.TypeOf(&dropIndex), map[uint16]hbuf.Descriptor{}, map[uint16]hbuf.Descriptor{
		1: hbuf.NewStringDescriptor(unsafe.Offsetof(dropIndex.TableName), false),
		2: hbuf.NewStringDescriptor(unsafe.Offsetof(dropIndex.IndexName), false),
	})
})

// DropIndex 独立 DROP INDEX 语句的日志。
type DropIndex struct {
	TableName string `json:"table_name,omitempty" hbuf:"1"` //
	IndexName string `json:"index_name,omitempty" hbuf:"2"` //
}

func (g *DropIndex) Descriptors() hbuf.Descriptor {
	return dropIndexDescriptor.Desc()
}

func (g *DropIndex) GetTableName() string {
	return g.TableName
}

func (g *DropIndex) SetTableName(val string) {
	g.TableName = val
}

func (g *DropIndex) GetIndexName() string {
	return g.IndexName
}

func (g *DropIndex) SetIndexName(val string) {
	g.IndexName = val
}

var renameTableDescriptor = hbuf.NewSyncDescriptor(func() hbuf.Descriptor {
	var renameTable RenameTable
	return hbuf.NewDataDescriptor(0, false, reflect.TypeOf(&renameTable), map[uint16]hbuf.Descriptor{}, map[uint16]hbuf.Descriptor{
		1: hbuf.NewStringDescriptor(unsafe.Offsetof(renameTable.OldTableName), false),
		2: hbuf.NewStringDescriptor(unsafe.Offsetof(renameTable.NewTableName), false),
	})
})

type RenameTable struct {
	OldTableName string `json:"old_table_name,omitempty" hbuf:"1"` //
	NewTableName string `json:"new_table_name,omitempty" hbuf:"2"` //
}

func (g *RenameTable) Descriptors() hbuf.Descriptor {
	return renameTableDescriptor.Desc()
}

func (g *RenameTable) GetOldTableName() string {
	return g.OldTableName
}

func (g *RenameTable) SetOldTableName(val string) {
	g.OldTableName = val
}

func (g *RenameTable) GetNewTableName() string {
	return g.NewTableName
}

func (g *RenameTable) SetNewTableName(val string) {
	g.NewTableName = val
}

var truncateDescriptor = hbuf.NewSyncDescriptor(func() hbuf.Descriptor {
	var truncate Truncate
	return hbuf.NewDataDescriptor(0, false, reflect.TypeOf(&truncate), map[uint16]hbuf.Descriptor{}, map[uint16]hbuf.Descriptor{
		1: hbuf.NewStringDescriptor(unsafe.Offsetof(truncate.TableName), false),
	})
})

type Truncate struct {
	TableName string `json:"table_name,omitempty" hbuf:"1"` //
}

func (g *Truncate) Descriptors() hbuf.Descriptor {
	return truncateDescriptor.Desc()
}

func (g *Truncate) GetTableName() string {
	return g.TableName
}

func (g *Truncate) SetTableName(val string) {
	g.TableName = val
}

var posSyncedDescriptor = hbuf.NewSyncDescriptor(func() hbuf.Descriptor {
	var posSynced PosSynced
	return hbuf.NewDataDescriptor(0, false, reflect.TypeOf(&posSynced), map[uint16]hbuf.Descriptor{}, map[uint16]hbuf.Descriptor{
		1: hbuf.NewStringDescriptor(unsafe.Offsetof(posSynced.Pos), false),
	})
})

type PosSynced struct {
	Pos string `json:"pos,omitempty" hbuf:"1"` //
}

func (g *PosSynced) Descriptors() hbuf.Descriptor {
	return posSyncedDescriptor.Desc()
}

func (g *PosSynced) GetPos() string {
	return g.Pos
}

func (g *PosSynced) SetPos(val string) {
	g.Pos = val
}

var alterTableDescriptor = hbuf.NewSyncDescriptor(func() hbuf.Descriptor {
	var alterTable AlterTable
	return hbuf.NewDataDescriptor(0, false, reflect.TypeOf(&alterTable), map[uint16]hbuf.Descriptor{}, map[uint16]hbuf.Descriptor{
		1: hbuf.NewStringDescriptor(unsafe.Offsetof(alterTable.TableName), false),
		2: hbuf.NewInt32Descriptor(unsafe.Offsetof(alterTable.Action), false),
		3: hbuf.NewRefDescriptor(&Column{}, unsafe.Offsetof(alterTable.Column), false),
		4: hbuf.NewStringDescriptor(unsafe.Offsetof(alterTable.OldName), true),
		5: hbuf.NewStringDescriptor(unsafe.Offsetof(alterTable.NewName), true),
		6: hbuf.NewBoolDescriptor(unsafe.Offsetof(alterTable.Visible), true),
		7: hbuf.NewStringDescriptor(unsafe.Offsetof(alterTable.Definition), true),
		8: hbuf.NewStringDescriptor(unsafe.Offsetof(alterTable.CreateSql), false),
	})
})

type AlterTable struct {
	TableName  string      `json:"table_name,omitempty" hbuf:"1"` //
	Action     AlterAction `json:"action,omitempty" hbuf:"2"`     //
	Column     Column      `json:"column,omitempty" hbuf:"3"`     //新增/修改类动作的完整列定义；DropColumn 仅承载列名、AlterColumn 仅承载列名与 Default，均为部分列描述，消费端不可据此重建完整表结构。
	OldName    *string     `json:"old_name,omitempty" hbuf:"4"`   //CHANGE COLUMN / RENAME COLUMN 的旧列名，DROP INDEX / RENAME INDEX 的旧索引名。
	NewName    *string     `json:"new_name,omitempty" hbuf:"5"`   //RENAME COLUMN 的新列名，RENAME INDEX 的新索引名。
	Visible    *bool       `json:"visible,omitempty" hbuf:"6"`    //INDEX INVISIBLE 的可见性，nil 表示未声明。
	Definition *string     `json:"definition,omitempty" hbuf:"7"` //分区类 ALTER 还原后的子句（分区定义/名称/数量）。
	CreateSql  string      `json:"create_sql,omitempty" hbuf:"8"` //完整的表定义 SQL。
}

func (g *AlterTable) Descriptors() hbuf.Descriptor {
	return alterTableDescriptor.Desc()
}

func (g *AlterTable) GetTableName() string {
	return g.TableName
}

func (g *AlterTable) SetTableName(val string) {
	g.TableName = val
}

func (g *AlterTable) GetAction() AlterAction {
	return g.Action
}

func (g *AlterTable) SetAction(val AlterAction) {
	g.Action = val
}

// GetColumn Get 新增/修改类动作的完整列定义；DropColumn 仅承载列名、AlterColumn 仅承载列名与 Default，均为部分列描述，消费端不可据此重建完整表结构。
func (g *AlterTable) GetColumn() Column {
	return g.Column
}

// SetColumn Set 新增/修改类动作的完整列定义；DropColumn 仅承载列名、AlterColumn 仅承载列名与 Default，均为部分列描述，消费端不可据此重建完整表结构。
func (g *AlterTable) SetColumn(val Column) {
	g.Column = val
}

// GetOldName Get CHANGE COLUMN / RENAME COLUMN 的旧列名，DROP INDEX / RENAME INDEX 的旧索引名。
func (g *AlterTable) GetOldName() string {
	if nil == g.OldName {
		return ""
	}
	return *g.OldName
}

// SetOldName Set CHANGE COLUMN / RENAME COLUMN 的旧列名，DROP INDEX / RENAME INDEX 的旧索引名。
func (g *AlterTable) SetOldName(val string) {
	g.OldName = &val
}

// GetNewName Get RENAME COLUMN 的新列名，RENAME INDEX 的新索引名。
func (g *AlterTable) GetNewName() string {
	if nil == g.NewName {
		return ""
	}
	return *g.NewName
}

// SetNewName Set RENAME COLUMN 的新列名，RENAME INDEX 的新索引名。
func (g *AlterTable) SetNewName(val string) {
	g.NewName = &val
}

// GetVisible Get INDEX INVISIBLE 的可见性，nil 表示未声明。
func (g *AlterTable) GetVisible() bool {
	if nil == g.Visible {
		return false
	}
	return *g.Visible
}

// SetVisible Set INDEX INVISIBLE 的可见性，nil 表示未声明。
func (g *AlterTable) SetVisible(val bool) {
	g.Visible = &val
}

// GetDefinition Get 分区类 ALTER 还原后的子句（分区定义/名称/数量）。
func (g *AlterTable) GetDefinition() string {
	if nil == g.Definition {
		return ""
	}
	return *g.Definition
}

// SetDefinition Set 分区类 ALTER 还原后的子句（分区定义/名称/数量）。
func (g *AlterTable) SetDefinition(val string) {
	g.Definition = &val
}

// GetCreateSql Get 完整的表定义 SQL。
func (g *AlterTable) GetCreateSql() string {
	return g.CreateSql
}

// SetCreateSql Set 完整的表定义 SQL。
func (g *AlterTable) SetCreateSql(val string) {
	g.CreateSql = val
}
