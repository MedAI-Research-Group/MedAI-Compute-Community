package system

import (
	"fmt"
	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system/response"
)

var AutoCodeMssql = new(autoCodeMssql)

type autoCodeMssql struct{}

// GetDB 获取数据库的所有数据库名
// Author [piexlmax](https://github.com/piexlmax)
// Author [SliverHorn](https://github.com/SliverHorn)
func (s *autoCodeMssql) GetDB(businessDB string) (data []response.Db, err error) {
	var entities []response.Db
	sql := "select name AS 'database' from sys.databases;"
	if businessDB == "" {
		err = global.GVA_DB.Raw(sql).Scan(&entities).Error
	} else {
		err = global.GVA_DBList[businessDB].Raw(sql).Scan(&entities).Error
	}
	return entities, err
}

// GetTables 获取数据库的所有表名
// Author [piexlmax](https://github.com/piexlmax)
// Author [SliverHorn](https://github.com/SliverHorn)
func (s *autoCodeMssql) GetTables(businessDB string, dbName string) (data []response.Table, err error) {

	var entities []response.Table
	if dbName == "" || len(dbName) > 128 {
		return nil, fmt.Errorf("invalid database name")
	}
	// SQL Server cannot bind identifiers directly. Quote the catalog on the server
	// and pass user data separately from the statement.
	const query = `DECLARE @stmt nvarchar(max) = N'SELECT name AS table_name FROM ' + QUOTENAME(?) + N'.sys.tables';
EXEC sys.sp_executesql @stmt;`
	db := global.GVA_DB
	if businessDB != "" {
		db = global.GVA_DBList[businessDB]
	}
	if db == nil {
		return nil, fmt.Errorf("unknown database connection")
	}
	err = db.Raw(query, dbName).Scan(&entities).Error
	return entities, err
}

// GetColumn 获取指定数据库和指定数据表的所有字段名,类型值等
// Author [piexlmax](https://github.com/piexlmax)
// Author [SliverHorn](https://github.com/SliverHorn)
func (s *autoCodeMssql) GetColumn(businessDB string, tableName string, dbName string) (data []response.Column, err error) {
	var entities []response.Column

	if dbName == "" || len(dbName) > 128 || tableName == "" || len(tableName) > 128 {
		return nil, fmt.Errorf("invalid database or table name")
	}
	const query = `DECLARE @catalog nvarchar(258) = QUOTENAME(?);
DECLARE @target sysname = ?;
DECLARE @stmt nvarchar(max) = N'
SELECT sc.name AS column_name, st.name AS data_type, sc.max_length AS data_type_long,
    CASE WHEN sic.column_id IS NULL THEN 0 ELSE 1 END AS primary_key, sc.column_id
FROM ' + @catalog + N'.sys.tables so
JOIN ' + @catalog + N'.sys.columns sc ON sc.object_id = so.object_id
JOIN ' + @catalog + N'.sys.types st ON sc.user_type_id = st.user_type_id
LEFT JOIN ' + @catalog + N'.sys.indexes si ON si.object_id = so.object_id AND si.is_primary_key = 1
LEFT JOIN ' + @catalog + N'.sys.index_columns sic ON sic.object_id = si.object_id AND sic.index_id = si.index_id AND sic.column_id = sc.column_id
WHERE st.is_user_defined = 0 AND so.name = @name
ORDER BY sc.column_id';
EXEC sys.sp_executesql @stmt, N'@name sysname', @name = @target;`
	db := global.GVA_DB
	if businessDB != "" {
		db = global.GVA_DBList[businessDB]
	}
	if db == nil {
		return nil, fmt.Errorf("unknown database connection")
	}
	err = db.Raw(query, dbName, tableName).Scan(&entities).Error
	return entities, err
}
