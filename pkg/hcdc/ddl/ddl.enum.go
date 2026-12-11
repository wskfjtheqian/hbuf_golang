package ddl

import (
	"context"
	"github.com/wskfjtheqian/hbuf_golang/pkg/herror"
	"strconv"
	"strings"
)

// FieldType FieldType 列类型分类，CDC 行解码使用。
type FieldType int32

func (t FieldType) MarshalJSON() ([]byte, error) {
	return []byte(`"` + strconv.FormatInt(int64(t), 10) + `"`), nil
}

func (e *FieldType) UnmarshalJSON(data []byte) error {
	parseInt, err := strconv.ParseInt(strings.Trim(string(data), `"`), 10, 64)
	if err != nil {
		parseInt = 0
		herror.PrintStack(context.Background(), err)
	}
	*e = FieldType(parseInt)
	return nil
}

// FieldTypeNumber tinyint, smallint, int, bigint, year
const FieldTypeNumber FieldType = 1

// FieldTypeFloat float, double
const FieldTypeFloat FieldType = 2

// FieldTypeEnum enum
const FieldTypeEnum FieldType = 3

// FieldTypeSet set
const FieldTypeSet FieldType = 4

// FieldTypeString char, varchar, etc.
const FieldTypeString FieldType = 5

// FieldTypeDatetime datetime
const FieldTypeDatetime FieldType = 6

// FieldTypeTimestamp timestamp
const FieldTypeTimestamp FieldType = 7

// FieldTypeDate date
const FieldTypeDate FieldType = 8

// FieldTypeTime time
const FieldTypeTime FieldType = 9

// FieldTypeBit bit
const FieldTypeBit FieldType = 10

// FieldTypeJson json
const FieldTypeJson FieldType = 11

// FieldTypeDecimal decimal
const FieldTypeDecimal FieldType = 12

// FieldTypeMediumInt mediumint
const FieldTypeMediumInt FieldType = 13

// FieldTypeBinary binary, varbinary
const FieldTypeBinary FieldType = 14

// FieldTypePoint coordinates
const FieldTypePoint FieldType = 15

func (e FieldType) Pointer() *FieldType {
	pointer := e
	return &pointer
}

var fieldTypeMap = map[FieldType]string{
	FieldTypeNumber:    "Number",
	FieldTypeFloat:     "Float",
	FieldTypeEnum:      "Enum",
	FieldTypeSet:       "Set",
	FieldTypeString:    "String",
	FieldTypeDatetime:  "Datetime",
	FieldTypeTimestamp: "Timestamp",
	FieldTypeDate:      "Date",
	FieldTypeTime:      "Time",
	FieldTypeBit:       "Bit",
	FieldTypeJson:      "Json",
	FieldTypeDecimal:   "Decimal",
	FieldTypeMediumInt: "MediumInt",
	FieldTypeBinary:    "Binary",
	FieldTypePoint:     "Point",
}

func (e FieldType) ToName() string {
	return fieldTypeMap[e]
}

var fieldTypeValues = map[string]FieldType{
	"Number":    FieldTypeNumber,
	"Float":     FieldTypeFloat,
	"Enum":      FieldTypeEnum,
	"Set":       FieldTypeSet,
	"String":    FieldTypeString,
	"Datetime":  FieldTypeDatetime,
	"Timestamp": FieldTypeTimestamp,
	"Date":      FieldTypeDate,
	"Time":      FieldTypeTime,
	"Bit":       FieldTypeBit,
	"Json":      FieldTypeJson,
	"Decimal":   FieldTypeDecimal,
	"MediumInt": FieldTypeMediumInt,
	"Binary":    FieldTypeBinary,
	"Point":     FieldTypePoint,
}

func FieldTypeValues() map[string]FieldType {
	return fieldTypeValues
}

type Action int32

func (t Action) MarshalJSON() ([]byte, error) {
	return []byte(`"` + strconv.FormatInt(int64(t), 10) + `"`), nil
}

func (e *Action) UnmarshalJSON(data []byte) error {
	parseInt, err := strconv.ParseInt(strings.Trim(string(data), `"`), 10, 64)
	if err != nil {
		parseInt = 0
		herror.PrintStack(context.Background(), err)
	}
	*e = Action(parseInt)
	return nil
}

// ActionPosSynced 位置同步
const ActionPosSynced Action = 0

// ActionCreateSchema 创建模式
const ActionCreateSchema Action = 1

// ActionCreateTable 创建表
const ActionCreateTable Action = 2

// ActionRenameTable 重命名表
const ActionRenameTable Action = 3

// ActionAlterTable 修改表
const ActionAlterTable Action = 4

// ActionDropSchema 删除模式
const ActionDropSchema Action = 5

// ActionTruncate 截断表
const ActionTruncate Action = 6

// ActionInsert 插入数据
const ActionInsert Action = 7

// ActionUpdate 更新数据
const ActionUpdate Action = 8

// ActionDelete 删除数据
const ActionDelete Action = 9

// ActionDropTable 删除表
const ActionDropTable Action = 10

// ActionDropIndex 删除索引（独立 DROP INDEX 语句）
const ActionDropIndex Action = 11

// ActionDumpDone 全量同步完成标记（dump 完成时写入）：消费端据此确认全量数据
// 已完整写入，快照位点才允许持久化，防止 dump 中途退出后重启跳过全量导致数据缺失。
const ActionDumpDone Action = 12

func (e Action) Pointer() *Action {
	pointer := e
	return &pointer
}

var actionMap = map[Action]string{
	ActionPosSynced:    "PosSynced",
	ActionCreateSchema: "CreateSchema",
	ActionCreateTable:  "CreateTable",
	ActionRenameTable:  "RenameTable",
	ActionAlterTable:   "AlterTable",
	ActionDropSchema:   "DropSchema",
	ActionTruncate:     "Truncate",
	ActionInsert:       "Insert",
	ActionUpdate:       "Update",
	ActionDelete:       "Delete",
	ActionDropTable:    "DropTable",
	ActionDropIndex:    "DropIndex",
	ActionDumpDone:     "DumpDone",
}

func (e Action) ToName() string {
	return actionMap[e]
}

var actionValues = map[string]Action{
	"PosSynced":    ActionPosSynced,
	"CreateSchema": ActionCreateSchema,
	"CreateTable":  ActionCreateTable,
	"RenameTable":  ActionRenameTable,
	"AlterTable":   ActionAlterTable,
	"DropSchema":   ActionDropSchema,
	"Truncate":     ActionTruncate,
	"Insert":       ActionInsert,
	"Update":       ActionUpdate,
	"Delete":       ActionDelete,
	"DropTable":    ActionDropTable,
	"DropIndex":    ActionDropIndex,
	"DumpDone":     ActionDumpDone,
}

func ActionValues() map[string]Action {
	return actionValues
}

type AlterAction int32

func (t AlterAction) MarshalJSON() ([]byte, error) {
	return []byte(`"` + strconv.FormatInt(int64(t), 10) + `"`), nil
}

func (e *AlterAction) UnmarshalJSON(data []byte) error {
	parseInt, err := strconv.ParseInt(strings.Trim(string(data), `"`), 10, 64)
	if err != nil {
		parseInt = 0
		herror.PrintStack(context.Background(), err)
	}
	*e = AlterAction(parseInt)
	return nil
}

// AlterActionAddColumn 添加列
const AlterActionAddColumn AlterAction = 0

// AlterActionDropColumn 删除列
const AlterActionDropColumn AlterAction = 1

// AlterActionModifyColumn 修改列（MODIFY / CHANGE）
const AlterActionModifyColumn AlterAction = 2

// AlterActionRenameColumn 重命名列
const AlterActionRenameColumn AlterAction = 3

// AlterActionAlterColumn 修改列默认值（SET / DROP DEFAULT）
const AlterActionAlterColumn AlterAction = 4

// AlterActionDropIndex 删除索引
const AlterActionDropIndex AlterAction = 5

// AlterActionDropPrimaryKey 删除主键
const AlterActionDropPrimaryKey AlterAction = 6

// AlterActionRenameIndex 重命名索引
const AlterActionRenameIndex AlterAction = 7

// AlterActionIndexInvisible 索引可见性
const AlterActionIndexInvisible AlterAction = 8

// AlterActionAddPartitions 添加分区
const AlterActionAddPartitions AlterAction = 9

// AlterActionDropPartition 删除分区
const AlterActionDropPartition AlterAction = 10

// AlterActionTruncatePartition 清空分区
const AlterActionTruncatePartition AlterAction = 11

// AlterActionCoalescePartitions 合并分区
const AlterActionCoalescePartitions AlterAction = 12

// AlterActionReorganizePartition 重组分区
const AlterActionReorganizePartition AlterAction = 13

// AlterActionRemovePartitioning 移除分区
const AlterActionRemovePartitioning AlterAction = 14

func (e AlterAction) Pointer() *AlterAction {
	pointer := e
	return &pointer
}

var alterActionMap = map[AlterAction]string{
	AlterActionAddColumn:           "AddColumn",
	AlterActionDropColumn:          "DropColumn",
	AlterActionModifyColumn:        "ModifyColumn",
	AlterActionRenameColumn:        "RenameColumn",
	AlterActionAlterColumn:         "AlterColumn",
	AlterActionDropIndex:           "DropIndex",
	AlterActionDropPrimaryKey:      "DropPrimaryKey",
	AlterActionRenameIndex:         "RenameIndex",
	AlterActionIndexInvisible:      "IndexInvisible",
	AlterActionAddPartitions:       "AddPartitions",
	AlterActionDropPartition:       "DropPartition",
	AlterActionTruncatePartition:   "TruncatePartition",
	AlterActionCoalescePartitions:  "CoalescePartitions",
	AlterActionReorganizePartition: "ReorganizePartition",
	AlterActionRemovePartitioning:  "RemovePartitioning",
}

func (e AlterAction) ToName() string {
	return alterActionMap[e]
}

var alterActionValues = map[string]AlterAction{
	"AddColumn":           AlterActionAddColumn,
	"DropColumn":          AlterActionDropColumn,
	"ModifyColumn":        AlterActionModifyColumn,
	"RenameColumn":        AlterActionRenameColumn,
	"AlterColumn":         AlterActionAlterColumn,
	"DropIndex":           AlterActionDropIndex,
	"DropPrimaryKey":      AlterActionDropPrimaryKey,
	"RenameIndex":         AlterActionRenameIndex,
	"IndexInvisible":      AlterActionIndexInvisible,
	"AddPartitions":       AlterActionAddPartitions,
	"DropPartition":       AlterActionDropPartition,
	"TruncatePartition":   AlterActionTruncatePartition,
	"CoalescePartitions":  AlterActionCoalescePartitions,
	"ReorganizePartition": AlterActionReorganizePartition,
	"RemovePartitioning":  AlterActionRemovePartitioning,
}

func AlterActionValues() map[string]AlterAction {
	return alterActionValues
}
