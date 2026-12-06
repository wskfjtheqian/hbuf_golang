package canal

import (
	"strings"

	"github.com/pingcap/tidb/pkg/parser/ast"
)

// 本文件实现 CREATE TABLE AST 的增量演进。内存表结构不再通过 GetTable 重载源库
// 最新结构：从旧位点恢复时 binlog 中待重放的历史 DML 是旧结构数据，重载会得到
// 超前于数据的结构，导致行解码列序错位。改为按 binlog 中的 ALTER / 索引 DDL 事件
// 在旧结构快照上逐步应用变更，内存结构始终与事件时刻的源库结构一致。

// columnIndex 按列名定位列下标（大小写不敏感），未找到返回 -1。
func columnIndex(cols []*ast.ColumnDef, name string) int {
	for i, col := range cols {
		if strings.EqualFold(col.Name.Name.O, name) {
			return i
		}
	}
	return -1
}

// insertColumns 把新列插入列列表：position 为 nil 追加到末尾；FIRST 插入开头；
// AFTER 相对列定位失败时追加到末尾（源库执行成功的事件相对列必然存在，兜底不丢列）。
func insertColumns(cols []*ast.ColumnDef, add []*ast.ColumnDef, pos *ast.ColumnPosition) []*ast.ColumnDef {
	if pos == nil {
		return append(cols, add...)
	}
	switch pos.Tp {
	case ast.ColumnPositionFirst:
		return append(append(make([]*ast.ColumnDef, 0, len(cols)+len(add)), add...), cols...)
	case ast.ColumnPositionAfter:
		if pos.RelativeColumn != nil {
			if i := columnIndex(cols, pos.RelativeColumn.Name.O); i >= 0 {
				out := make([]*ast.ColumnDef, 0, len(cols)+len(add))
				out = append(out, cols[:i+1]...)
				out = append(out, add...)
				return append(out, cols[i+1:]...)
			}
		}
	}
	return append(cols, add...)
}

// addConstraint 追加约束：主键与同名约束先移除旧定义（覆盖语义，与 MySQL 的
// ADD PRIMARY KEY 替换旧主键、同名索引覆盖对齐）。
func addConstraint(stmt *ast.CreateTableStmt, constraint *ast.Constraint) {
	if constraint.Tp == ast.ConstraintPrimaryKey {
		dropPrimaryKey(stmt)
	}
	if name := constraint.Name; name != "" {
		dropConstraint(stmt, name)
	}
	stmt.Constraints = append(stmt.Constraints, constraint)
}

// dropPrimaryKey 删除主键约束：解析后的主键约束可能未命名（Name 为空），按类型匹配。
func dropPrimaryKey(stmt *ast.CreateTableStmt) {
	kept := stmt.Constraints[:0]
	for _, constraint := range stmt.Constraints {
		if constraint.Tp == ast.ConstraintPrimaryKey {
			continue
		}
		kept = append(kept, constraint)
	}
	stmt.Constraints = kept
}

// dropConstraint 按名删除约束（大小写不敏感），返回是否删除。
func dropConstraint(stmt *ast.CreateTableStmt, name string) bool {
	kept := stmt.Constraints[:0]
	dropped := false
	for _, constraint := range stmt.Constraints {
		if strings.EqualFold(constraint.Name, name) {
			dropped = true
			continue
		}
		kept = append(kept, constraint)
	}
	stmt.Constraints = kept
	return dropped
}

// constraintUsesColumn 判断约束是否引用指定列（索引列与索引定义中的表达式）。
func constraintUsesColumn(constraint *ast.Constraint, colName string) bool {
	for _, key := range constraint.Keys {
		if key.Column != nil && strings.EqualFold(key.Column.Name.O, colName) {
			return true
		}
	}
	if constraint.Refer != nil {
		for _, key := range constraint.Refer.IndexPartSpecifications {
			if key.Column != nil && strings.EqualFold(key.Column.Name.O, colName) {
				return true
			}
		}
	}
	return false
}

// dropColumnConstraints 删除引用指定列的约束：DROP COLUMN 成功后源库中引用该列的
// 索引、主键、唯一键、外键均被级联删除，内存结构保持一致。
func dropColumnConstraints(stmt *ast.CreateTableStmt, colName string) {
	kept := stmt.Constraints[:0]
	for _, constraint := range stmt.Constraints {
		if constraintUsesColumn(constraint, colName) {
			continue
		}
		kept = append(kept, constraint)
	}
	stmt.Constraints = kept
}

// renameColumnRefs 把约束中引用旧列名的索引列名同步为新名：MySQL 对 RENAME/CHANGE
// COLUMN 自动更新引用该列的索引定义（键名不变、列引用跟随改名），快照保持一致。
func renameColumnRefs(stmt *ast.CreateTableStmt, oldName, newName string) {
	for _, constraint := range stmt.Constraints {
		for _, key := range constraint.Keys {
			if key.Column != nil && strings.EqualFold(key.Column.Name.O, oldName) {
				key.Column.Name = ast.NewCIStr(newName)
			}
		}
		if constraint.Refer != nil {
			for _, key := range constraint.Refer.IndexPartSpecifications {
				if key.Column != nil && strings.EqualFold(key.Column.Name.O, oldName) {
					key.Column.Name = ast.NewCIStr(newName)
				}
			}
		}
	}
}

// applyAlterSpec 在 CREATE TABLE AST 上增量应用一个 ALTER TABLE 子句。
// 返回 false 表示子句不支持且结构未更新（如分区合并/重组），调用方跳过结构更新。
func applyAlterSpec(stmt *ast.CreateTableStmt, spec *ast.AlterTableSpec) bool {
	switch spec.Tp {
	case ast.AlterTableAddColumns:
		stmt.Cols = insertColumns(stmt.Cols, spec.NewColumns, spec.Position)
	case ast.AlterTableDropColumn:
		name := ""
		if spec.OldColumnName != nil {
			name = spec.OldColumnName.Name.O
		} else if len(spec.NewColumns) > 0 {
			name = spec.NewColumns[0].Name.Name.O
		}
		i := columnIndex(stmt.Cols, name)
		if i < 0 {
			return false
		}
		stmt.Cols = append(stmt.Cols[:i], stmt.Cols[i+1:]...)
		dropColumnConstraints(stmt, name)
	case ast.AlterTableModifyColumn, ast.AlterTableChangeColumn:
		// MODIFY 用 NewColumns[0].Name 定位；CHANGE 用 OldColumnName 定位旧列，
		// NewColumns[0].Name 是新名（若与旧名不同则等价于改名 + 重定义）。
		name := ""
		if spec.OldColumnName != nil {
			name = spec.OldColumnName.Name.O
		}
		if len(spec.NewColumns) == 0 {
			return false
		}
		if name == "" {
			name = spec.NewColumns[0].Name.Name.O
		}
		i := columnIndex(stmt.Cols, name)
		if i < 0 {
			return false
		}
		if newName := spec.NewColumns[0].Name.Name.O; !strings.EqualFold(newName, name) {
			renameColumnRefs(stmt, name, newName)
		}
		// 无位置信息原位替换；带 FIRST/AFTER 时先摘除旧列再按位置插回。
		if spec.Position == nil || spec.Position.Tp == ast.ColumnPositionNone {
			stmt.Cols[i] = spec.NewColumns[0]
		} else {
			cols := append(stmt.Cols[:i], stmt.Cols[i+1:]...)
			stmt.Cols = insertColumns(cols, spec.NewColumns, spec.Position)
		}
	case ast.AlterTableRenameColumn:
		if spec.OldColumnName == nil || spec.NewColumnName == nil {
			return false
		}
		oldName := spec.OldColumnName.Name.O
		i := columnIndex(stmt.Cols, oldName)
		if i < 0 {
			return false
		}
		stmt.Cols[i].Name = spec.NewColumnName
		if !strings.EqualFold(oldName, spec.NewColumnName.Name.O) {
			renameColumnRefs(stmt, oldName, spec.NewColumnName.Name.O)
		}
	case ast.AlterTableAlterColumn:
		// parser 将 SET DEFAULT 编码为 ColumnOptionNoOption + Expr；无该 Option
		// 即 DROP DEFAULT。先把列上的旧 DEFAULT 选项移除，再按需重挂。
		name := ""
		if len(spec.NewColumns) > 0 {
			name = spec.NewColumns[0].Name.Name.O
		} else if spec.OldColumnName != nil {
			name = spec.OldColumnName.Name.O
		}
		i := columnIndex(stmt.Cols, name)
		if i < 0 {
			return false
		}
		col := stmt.Cols[i]
		kept := col.Options[:0]
		for _, opt := range col.Options {
			if opt.Tp == ast.ColumnOptionDefaultValue || opt.Tp == ast.ColumnOptionNoOption {
				continue
			}
			kept = append(kept, opt)
		}
		col.Options = kept
		if len(spec.NewColumns) > 0 {
			for _, opt := range spec.NewColumns[0].Options {
				if opt.Tp == ast.ColumnOptionNoOption && opt.Expr != nil {
					col.Options = append(col.Options, &ast.ColumnOption{
						Tp:   ast.ColumnOptionDefaultValue,
						Expr: opt.Expr,
					})
					break
				}
			}
		}
	case ast.AlterTableAddConstraint:
		if spec.Constraint != nil {
			addConstraint(stmt, spec.Constraint)
		} else {
			for _, constraint := range spec.NewConstraints {
				addConstraint(stmt, constraint)
			}
		}
	case ast.AlterTableDropPrimaryKey:
		dropPrimaryKey(stmt)
	case ast.AlterTableDropIndex, ast.AlterTableDropForeignKey:
		dropConstraint(stmt, spec.Name)
	case ast.AlterTableRenameIndex:
		for _, constraint := range stmt.Constraints {
			if strings.EqualFold(constraint.Name, spec.FromKey.O) {
				constraint.Name = spec.ToKey.O
			}
		}
	case ast.AlterTableIndexInvisible:
		for _, constraint := range stmt.Constraints {
			if !strings.EqualFold(constraint.Name, spec.IndexName.O) {
				continue
			}
			if constraint.Option == nil {
				constraint.Option = &ast.IndexOption{}
			}
			constraint.Option.Visibility = spec.Visibility
		}
	case ast.AlterTableRenameTable:
		// ALTER TABLE ... RENAME TO：更新建表语句中的表名，旧名映射由调用方清理。
		if spec.NewTable == nil {
			return false
		}
		stmt.Table.Name = spec.NewTable.Name
	case ast.AlterTableAddPartitions:
		if stmt.Partition == nil {
			return false
		}
		stmt.Partition.Definitions = append(stmt.Partition.Definitions, spec.PartDefinitions...)
	case ast.AlterTableDropPartition:
		if stmt.Partition == nil || len(spec.PartitionNames) == 0 {
			return false
		}
		stmt.Partition.Definitions = filterPartitions(stmt.Partition.Definitions, spec.PartitionNames)
	case ast.AlterTableReorganizePartition:
		// REORGANIZE p1 INTO (p2, p3)：新分区定义替换被重组分区的原位置，
		// 保持分区定义顺序与源库一致。
		if stmt.Partition == nil || len(spec.PartitionNames) == 0 {
			return false
		}
		replaced := false
		kept := make([]*ast.PartitionDefinition, 0, len(stmt.Partition.Definitions)+len(spec.PartDefinitions))
		for _, def := range stmt.Partition.Definitions {
			if partitionNameIn(def.Name.O, spec.PartitionNames) {
				if !replaced {
					kept = append(kept, spec.PartDefinitions...)
					replaced = true
				}
				continue
			}
			kept = append(kept, def)
		}
		stmt.Partition.Definitions = kept
	case ast.AlterTableRemovePartitioning:
		stmt.Partition = nil
	case ast.AlterTableTruncatePartition:
		// TRUNCATE PARTITION 仅清数据，分区定义不变。
	case ast.AlterTableCoalescePartitions, ast.AlterTableOption, ast.AlterTableAlgorithm,
		ast.AlterTableLock, ast.AlterTableOrderByColumns, ast.AlterTablePartitionAttributes,
		ast.AlterTablePartitionOptions, ast.AlterTableAttributes,
		ast.AlterTableExchangePartition:
		// 分区数量收缩（COALESCE）、表选项等不影响列解码的结构变更：跳过。
		return false
	default:
		return false
	}
	return true
}

// filterPartitions 过滤掉指定分区名的定义。
func filterPartitions(defs []*ast.PartitionDefinition, names []ast.CIStr) []*ast.PartitionDefinition {
	kept := make([]*ast.PartitionDefinition, 0, len(defs))
	for _, def := range defs {
		if !partitionNameIn(def.Name.O, names) {
			kept = append(kept, def)
		}
	}
	return kept
}

// partitionNameIn 判断分区名是否在列表中（大小写不敏感）。
func partitionNameIn(name string, names []ast.CIStr) bool {
	for _, n := range names {
		if strings.EqualFold(name, n.O) {
			return true
		}
	}
	return false
}

// applyCreateIndex 在 CREATE TABLE AST 上应用 CREATE [UNIQUE|FULLTEXT|SPATIAL] INDEX：
// 与 ALTER TABLE ADD CONSTRAINT 等价，把索引规格转成约束追加。
func applyCreateIndex(stmt *ast.CreateTableStmt, idx *ast.CreateIndexStmt) bool {
	if idx == nil || len(idx.IndexPartSpecifications) == 0 {
		return false
	}
	constraint := &ast.Constraint{
		Tp:     ast.ConstraintIndex,
		Name:   idx.IndexName,
		Keys:   idx.IndexPartSpecifications,
		Option: idx.IndexOption,
	}
	switch idx.KeyType {
	case ast.IndexKeyTypeUnique:
		constraint.Tp = ast.ConstraintUniq
	case ast.IndexKeyTypeFulltext:
		constraint.Tp = ast.ConstraintFulltext
	case ast.IndexKeyTypeVector:
		constraint.Tp = ast.ConstraintVector
	case ast.IndexKeyTypeColumnar:
		constraint.Tp = ast.ConstraintColumnar
	}
	addConstraint(stmt, constraint)
	return true
}

// applyDropIndex 在 CREATE TABLE AST 上应用 DROP INDEX（独立语句），与
// ALTER TABLE DROP INDEX 等价。
func applyDropIndex(stmt *ast.CreateTableStmt, name string) bool {
	return dropConstraint(stmt, name)
}
