package log

import (
	"context"
	"github.com/wskfjtheqian/hbuf_golang/pkg/herror"
	"strconv"
	"strings"
)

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

// ActionTruncate 截断表
const ActionTruncate Action = 5

// ActionInsert 插入数据
const ActionInsert Action = 6

// ActionUpdate 更新数据
const ActionUpdate Action = 7

// ActionDelete 删除数据
const ActionDelete Action = 8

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
	ActionTruncate:     "Truncate",
	ActionInsert:       "Insert",
	ActionUpdate:       "Update",
	ActionDelete:       "Delete",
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
	"Truncate":     ActionTruncate,
	"Insert":       ActionInsert,
	"Update":       ActionUpdate,
	"Delete":       ActionDelete,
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

const AlterActionAddColumn AlterAction = 0

func (e AlterAction) Pointer() *AlterAction {
	pointer := e
	return &pointer
}

var alterActionMap = map[AlterAction]string{
	AlterActionAddColumn: "AddColumn",
}

func (e AlterAction) ToName() string {
	return alterActionMap[e]
}

var alterActionValues = map[string]AlterAction{
	"AddColumn": AlterActionAddColumn,
}

func AlterActionValues() map[string]AlterAction {
	return alterActionValues
}
