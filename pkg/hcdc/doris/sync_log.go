package doris

import (
	"context"
	"regexp"
	"strconv"
	"strings"

	"github.com/pingcap/tidb/pkg/parser"
	pmysql "github.com/pingcap/tidb/pkg/parser/mysql"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hcdc/canal"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hcdc/ddl"
	"github.com/wskfjtheqian/hbuf_golang/pkg/herror"
)

// dorisNoDefaultTypes 是 Doris 不支持 DEFAULT 子句的类型集合（与 hcdc 保持一致）：
// 聚合类型与半结构化类型无法承载上游列的默认值，建表/改表时跳过 Default。
var dorisNoDefaultTypes = map[string]bool{
	"BITMAP": true, "HLL": true, "QUANTILE_STATE": true, "AGG_STATE": true,
	"ARRAY": true, "MAP": true, "STRUCT": true, "VARIANT": true, "JSON": true,
}

// logColumnToDorisType 将日志列的 MySQL 类型码映射为 Doris 类型与参数，
// 语义对齐 hcdc 的 ToDorisType（DECIMALV3/DATEV2/DATETIMEV2 等推荐类型）。
// 带 CustomType=Bitmap32/64 注释标记的列映射为 BITMAP（与 hcdc 一致）。
func logColumnToDorisType(col *ddl.Column) (string, string) {
	if canal.BitmapColumnType(col) != "" {
		return "BITMAP", ""
	}
	args := col.Args
	switch args.TypeCode {
	case pmysql.TypeTiny:
		return "TINYINT", "(4)"
	case pmysql.TypeShort:
		return "SMALLINT", "(5)"
	case pmysql.TypeInt24:
		return "INT", "(11)"
	case pmysql.TypeLong:
		return "INT", "(11)"
	case pmysql.TypeLonglong:
		return "BIGINT", "(20)"
	case pmysql.TypeFloat:
		return "FLOAT", ""
	case pmysql.TypeDouble:
		return "DOUBLE", ""
	case pmysql.TypeNewDecimal:
		if args.Length == nil || args.Scale == nil {
			return "DECIMALV3", "(9, 0)"
		}
		return "DECIMALV3", "(" + strconv.Itoa(int(*args.Length)) + ", " + strconv.Itoa(int(*args.Scale)) + ")"
	case pmysql.TypeDate, uint8(pmysql.TypeNewDate):
		return "DATEV2", ""
	case pmysql.TypeDatetime, uint8(pmysql.TypeTimestamp):
		// 保留小数秒精度：源 DATETIME(fsp)/TIMESTAMP(fsp) 映射为 DATETIMEV2(fsp)，
		// 否则 Doris 默认秒级精度会把微秒截断（源无显式精度时语义一致，不输出参数）。
		// Doris DATETIMEV2 精度上限为 6，超出时收敛到 6（MySQL 服务端不会产生 >6 的 fsp，仅防御）。
		if args.Scale != nil && *args.Scale > 0 {
			return "DATETIMEV2", "(" + strconv.Itoa(min(int(*args.Scale), 6)) + ")"
		}
		return "DATETIMEV2", ""
	case pmysql.TypeDuration:
		return "TIME", ""
	case pmysql.TypeYear:
		return "SMALLINT", ""
	case pmysql.TypeVarchar, uint8(pmysql.TypeVarString), uint8(pmysql.TypeString):
		if args.Length == nil || *args.Length <= 0 {
			return "VARCHAR", "(255)"
		}
		n := min(int64(*args.Length)*4, 65533)
		return "VARCHAR", "(" + strconv.FormatInt(n, 10) + ")"
	case pmysql.TypeTinyBlob, pmysql.TypeBlob, pmysql.TypeMediumBlob, pmysql.TypeLongBlob:
		// 仅显式 binary 字符集的列才是二进制数据；charset 为空表示继承表级字符集
		// （文本类，如 TEXT 列列级 charset 为空），映射 STRING。误判 VARIANT 会导致
		// 空串等非 JSON 值被 Doris 解析为 NULL。
		if args.Charset == "binary" {
			return "VARIANT", ""
		}
		return "STRING", ""
	case pmysql.TypeJSON:
		return "JSON", ""
	case pmysql.TypeEnum, pmysql.TypeSet:
		return "VARCHAR", "(255)"
	case pmysql.TypeGeometry:
		return "STRING", ""
	default:
		return "VARIANT", ""
	}
}

// logColumnToDefinition 只在建表和新增列时补默认值，MODIFY 保留原定义。
func logColumnToDefinition(col *ddl.Column, newColumn bool) string {
	typ, args := logColumnToDorisType(col)
	notNull := typ == "BITMAP" || (col.Nullable != nil && !*col.Nullable)
	var def string
	if col.DefaultValue != nil && col.DefaultValue.Sql != "" {
		if !dorisNoDefaultTypes[typ] {
			def = cleanDefault(typ, col.DefaultValue.Sql)
		}
	} else if newColumn && notNull {
		switch typ {
		case "TINYINT", "SMALLINT", "INT", "BIGINT", "FLOAT", "DOUBLE", "DECIMALV3":
			def = "'0'"
		case "STRING", "VARCHAR":
			def = "''"
			if col.Args.TypeCode == pmysql.TypeEnum && len(col.EnumValues) > 0 {
				// MariaDB 默认取首项。Doris 3.0 建表时用双引号避免单引号截断枚举值。
				def = strconv.Quote(col.EnumValues[0])
			}
		case "DATEV2":
			// 与 canal.valueToString 对零日期的转换保持一致。
			def = "'1970-01-01'"
		case "DATETIMEV2":
			def = "'1970-01-01 00:00:00'"
		case "TIME":
			def = "'00:00:00'"
		case "JSON", "VARIANT":
			// Doris 只允许 NULL 默认值，历史行按 NULL 填充。
			notNull = false
		}
	}

	var s strings.Builder
	s.WriteString("`")
	s.WriteString(col.Name)
	s.WriteString("` ")
	s.WriteString(typ)
	s.WriteString(args)
	if notNull {
		s.WriteString(" NOT NULL")
	}
	if def != "" {
		s.WriteString(" DEFAULT ")
		s.WriteString(def)
	}
	comment := col.Comment
	if typ == "BITMAP" {
		comment += "数据已在，只是BITMAP类型的数据在工具不能正常显示"
	}
	if comment != "" {
		s.WriteString(" COMMENT '")
		s.WriteString(strings.ReplaceAll(comment, "'", "\\'"))
		s.WriteString("'")
	}
	return s.String()
}

// logCreateTableToSQL 还原 Doris 建表语句（参考 hcdc createTable 骨架：
// ENGINE=OLAP、UNIQUE KEY、DISTRIBUTED BY HASH、RANGE 自动分区与动态副本数）。
func logCreateTableToSQL(schema string, create *ddl.Table, repNum int) string {
	// 主键列来自 PRIMARY 索引；Doris 唯一键模型以主键作为 UNIQUE KEY 与分布键。
	keys := make([]string, 0)
	for i := range create.Indexes {
		if strings.EqualFold(create.Indexes[i].Name, "PRIMARY") {
			keys = create.Indexes[i].Columns
			break
		}
	}

	var s strings.Builder
	s.WriteString("CREATE TABLE IF NOT EXISTS `")
	s.WriteString(schema)
	s.WriteString("`.`")
	s.WriteString(create.Name)
	s.WriteString("` (\n")
	columns := reorderKeyColumns(create.Columns, keys)
	for i := range columns {
		s.WriteString(" ")
		s.WriteString(logColumnToDefinition(&columns[i], true))
		if i < len(columns)-1 {
			s.WriteString(",")
		}
		s.WriteString("\n")
	}
	s.WriteString(") ENGINE=OLAP\n")

	if len(keys) > 0 {
		keySql := quoteColumns(keys)
		s.WriteString("UNIQUE KEY(")
		s.WriteString(keySql)
		s.WriteString(")\n")
		s.WriteString("DISTRIBUTED BY HASH(")
		s.WriteString(keySql)
		s.WriteString(") BUCKETS 8\n")
	}

	// RANGE 分区（且表达式为简单列名）转 Doris 自动分区，写入数据时自动扩展。
	if create.Partition != nil &&
		strings.HasPrefix(strings.ToUpper(create.Partition.Method), "RANGE") &&
		isPlainColumnName(create.Partition.Expression) {
		s.WriteString("AUTO PARTITION BY RANGE (DATE_TRUNC(`")
		s.WriteString(create.Partition.Expression)
		s.WriteString("`, 'DAY')) ()\n")
	}

	s.WriteString("PROPERTIES (\n")
	if len(keys) > 0 {
		s.WriteString("  \"replication_num\" = \"")
		s.WriteString(strconv.Itoa(repNum))
		s.WriteString("\",\n  \"enable_unique_key_merge_on_write\" = \"true\"\n")
	} else {
		s.WriteString("  \"replication_num\" = \"")
		s.WriteString(strconv.Itoa(repNum))
		s.WriteString("\"\n")
	}
	s.WriteString(");")
	return s.String()
}

// reorderKeyColumns 把主键列重排到列列表最前：Doris 唯一键模型要求 key 列是
// schema 的有序前缀（源表联合主键未必是列序前缀，如 admin_login 主键
// (id, create_time) 而 create_time 排在尾部，建表会报 Key columns should be a
// ordered prefix of the schema）。StreamLoad 按列名映射，数据端无需感知列序变化。
// key 列按 key 顺序置于最前，其余列保持源顺序；无主键时原样返回。
func reorderKeyColumns(columns []ddl.Column, keys []string) []ddl.Column {
	if len(keys) == 0 || len(columns) == 0 {
		return columns
	}
	isKey := make(map[string]bool, len(keys))
	for _, k := range keys {
		isKey[strings.ToLower(k)] = true
	}
	out := make([]ddl.Column, 0, len(columns))
	// 先按 key 声明顺序输出 key 列。
	for _, k := range keys {
		for i := range columns {
			if strings.EqualFold(columns[i].Name, k) {
				out = append(out, columns[i])
				break
			}
		}
	}
	// 再输出非 key 列（保持源顺序）。
	for i := range columns {
		if !isKey[strings.ToLower(columns[i].Name)] {
			out = append(out, columns[i])
		}
	}
	return out
}

var numericDefault = regexp.MustCompile(`^[+-]?(\d+(\.\d*)?|\.\d+)([eE][+-]?\d+)?$`)

// cleanDefault 清洗列 DEFAULT 为 Doris 可解析形式：
// 零日期（'0000-00-00...'）Doris 无法解析，返回空串跳过 DEFAULT；
// 日期时间列的 current_timestamp(n) 带精度写法归一化为 CURRENT_TIMESTAMP。
func cleanDefault(typ, def string) string {
	literal := strings.TrimSpace(def)
	// 兼容要求数值默认值带引号的 Doris 解析器，保留原始精度。
	if numericDefault.MatchString(literal) {
		return "'" + literal + "'"
	}
	unquoted := strings.Trim(literal, "'\"")
	if strings.HasPrefix(unquoted, "0000-00-00") {
		return ""
	}
	if typ == "DATETIMEV2" || typ == "DATEV2" {
		lower := strings.ToLower(unquoted)
		if lower == "current_timestamp()" || strings.HasPrefix(lower, "current_timestamp(") {
			return "CURRENT_TIMESTAMP"
		}
	}
	return def
}

// logAlterTableToSQL 将 ALTER TABLE 日志还原为 Doris 可执行的 ALTER 子句；
// Doris 不支持的动作（DROP PRIMARY KEY/索引重命名/索引可见性/分区类）返回空串跳过：
// 目标模型无主键与索引可见性概念，AUTO 分区下分区变更亦无需手动维护。
func logAlterTableToSQL(alt *ddl.AlterTable) string {
	switch alt.Action {
	case ddl.AlterActionAddColumn:
		if alt.Column.Name == "" {
			return ""
		}
		return "ADD COLUMN " + logColumnToDefinition(&alt.Column, true)
	case ddl.AlterActionDropColumn:
		if alt.Column.Name == "" {
			return ""
		}
		return "DROP COLUMN `" + alt.Column.Name + "`"
	case ddl.AlterActionModifyColumn:
		if alt.Column.Name == "" {
			return ""
		}
		return "MODIFY COLUMN " + logColumnToDefinition(&alt.Column, false)
	case ddl.AlterActionRenameColumn:
		if alt.OldName == nil || alt.NewName == nil {
			return ""
		}
		return "RENAME COLUMN `" + *alt.OldName + "` `" + *alt.NewName + "`"
	case ddl.AlterActionAlterColumn:
		// SET DEFAULT 还原执行；DROP DEFAULT（无 Default）在 Doris 中无对应语法，跳过。
		// 零日期默认值（如 '0000-00-00'）Doris 无法解析，同样跳过。
		if alt.Column.DefaultValue == nil || alt.Column.DefaultValue.Sql == "" {
			return ""
		}
		def := cleanDefault("", alt.Column.DefaultValue.Sql) // SET DEFAULT 日志无列类型信息
		if def == "" {
			return ""
		}
		return "ALTER COLUMN `" + alt.Column.Name + "` SET DEFAULT " + def
	case ddl.AlterActionDropIndex:
		if alt.OldName == nil || *alt.OldName == "" {
			return ""
		}
		return "DROP INDEX `" + *alt.OldName + "`"
	default:
		return ""
	}
}

// quoteColumns 把列名列表拼为 `a`, `b` 形式。
func quoteColumns(columns []string) string {
	quoted := make([]string, 0, len(columns))
	for _, name := range columns {
		quoted = append(quoted, "`"+name+"`")
	}
	return strings.Join(quoted, ", ")
}

// isPlainColumnName 判断分区表达式是否为简单列名（不含空格与括号），
// 复杂表达式无法转 Doris 自动分区，交由调用方跳过。
func isPlainColumnName(expr string) bool {
	return expr != "" && !strings.ContainsAny(expr, " ()")
}

// CreateTable 按源库 CREATE TABLE 语句在 Doris 创建目标库表，表结构翻译与日志消费的
// CreateTable 动作一致（建库、类型映射、分区、主键），供全量同步初始化目标库使用。
func (d *Doris) CreateTable(ctx context.Context, srcSchema, create string) error {
	stmts, _, err := parser.New().Parse(create, "", "")
	if err != nil {
		return herror.Wrap(err)
	}
	createLog := canal.ParseCreateTable(stmts)
	if createLog == nil {
		return herror.NewError("parse create table failed")
	}
	// 全量同步前目标库可能不存在，先确保库存在（与消费端 CreateTable 动作一致）。
	if err := d.exec(ctx, "CREATE DATABASE IF NOT EXISTS `"+d.targetSchema(srcSchema)+"`"); err != nil {
		return err
	}
	num, err := d.GetReplicationNum(ctx)
	if err != nil {
		return err
	}
	if num > 3 {
		num = 3
	}
	_, err = d.retry(ctx, func(ctx context.Context) (bool, error) {
		return true, d.exec(ctx, logCreateTableToSQL(d.targetSchema(srcSchema), createLog, num))
	})
	return err
}
