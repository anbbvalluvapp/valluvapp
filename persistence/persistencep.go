package persistence

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"strings"
	"valluvapp/core"
	"valluvapp/dmodelcore"

	//start hydrate_depth_crud_fixes
	"valluvapp/dmodels/coremodel"
	//end hydrate_depth_crud_fixes
)

// RowScanner is an interface that both sql.Row and sql.Rows satisfy for a single row.
type RowScanner interface {
	Scan(dest ...any) error
}

func seedRootVisited(table *dmodelcore.Table, entities ...any) map[string]bool {
	visited := make(map[string]bool)
	pkCol, hasPK := table.GetColumn(core.ID_ATTR_NAME, "")
	for _, ent := range entities {
		if ent == nil {
			continue
		}
		var id uint64
		if entityType, ok := ent.(core.EntityType); ok {
			id = entityType.GetId()
		} else if hasPK && len(pkCol.FieldIndex) > 0 {
			v := reflect.ValueOf(ent)
			if v.Kind() == reflect.Pointer {
				v = v.Elem()
			}
			if v.IsValid() && v.Kind() == reflect.Struct {
				id = v.FieldByIndex(pkCol.FieldIndex).Uint()
			}
		}
		if id > 0 {
			visited[fmt.Sprintf("%s:%d", table.Type.Name(), id)] = true
		}
	}
	return visited
}

func setPKValue(entity any, schema *dmodelcore.Schema, id uint64) {
	var table *dmodelcore.Table
	if schema != nil {
		table = schema.GetTableForType(context.TODO(), core.GetUnderlyingType(entity))
	}
	if table == nil {
		for _, s := range dmodelcore.GetSchemas() {
			if t := s.GetTableForType(context.TODO(), core.GetUnderlyingType(entity)); t != nil {
				table = t
				break
			}
		}
	}
	if table == nil {
		return
	}
	v := reflect.ValueOf(entity)
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	for _, col := range table.Columns {
		if col.IsPK {
			fieldVal := v.FieldByIndex(col.FieldIndex)
			if fieldVal.CanSet() {
				fieldVal.SetUint(id)
			}
			break
		}
	}
}

func hydrateRelations(ctx context.Context, db *sql.DB, schema *dmodelcore.Schema, engine *RepositoryEngine, entities []any, table *dmodelcore.Table, depth int, visited map[string]bool, allowRead TableReadGuard) error {
	if depth <= 0 || table == nil || len(entities) == 0 {
		return nil
	}

	for _, rel := range table.Relations {
		targetSchema, targetTable, cerr := dmodelcore.ResolveForName(dmodelcore.FullTableName(rel.TargetSchema, rel.RelatedToType.Name()))
		if cerr != nil {
			return cerr
		}
		if targetSchema == nil || targetTable == nil {
			continue
		}
		if allowRead != nil && !(rel.RelType == dmodelcore.BelongsTo && rel.RelatedToType == coremodel.TENANT_TYPE) && !allowRead(targetTable) {
			continue
		}

		switch rel.RelType {
		case dmodelcore.HasMany:
			var pkFieldIndex []int
			if col, ok := table.GetColumn(core.ID_ATTR_NAME, ""); ok {
				pkFieldIndex = col.FieldIndex
			}
			if len(pkFieldIndex) == 0 {
				continue
			}

			var rootIDs []any
			idToEntitiesMap := make(map[uint64][]reflect.Value)
			rootIDSet := make(map[uint64]bool)

			for _, entity := range entities {
				v := reflect.ValueOf(entity)
				if v.Kind() == reflect.Pointer {
					v = v.Elem()
				}
				fieldVal := v.FieldByName(rel.FieldName)
				if !fieldVal.IsValid() || !fieldVal.CanSet() {
					continue
				}

				rootID := v.FieldByIndex(pkFieldIndex).Uint()
				if rootID > 0 {
					// Fix 1: Deduplicate rootIDs to prevent blown-up IN (?,?) queries
					if !rootIDSet[rootID] {
						rootIDs = append(rootIDs, rootID)
						rootIDSet[rootID] = true
					}
					idToEntitiesMap[rootID] = append(idToEntitiesMap[rootID], fieldVal)
				}
			}

			if len(rootIDs) == 0 {
				continue
			}

			//start hydrate_depth_crud_fixes
			// In HasMany, foreign key column is derived on the child (targetTable) pointing to parent table:
			// Convention is snake_case(parent_name)_id (e.g. "subscriber_id")
			derivedFK := rel.ForeignKey
			if derivedFK == "" {
				derivedFK = dmodelcore.ToSnakeCase(table.TypeName + core.ID_ATTR_NAME)
				if _, ok := targetTable.GetColumn("", derivedFK); !ok {
					for _, childRel := range targetTable.Relations {
						if childRel.RelType == dmodelcore.BelongsTo && childRel.RelatedToType == table.Type && childRel.ForeignKey != "" {
							derivedFK = childRel.ForeignKey
							break
						}
					}
				}
			}

			var fkColName string
			var fkFieldIndex []int
			var isFKCol bool
			var projections []string
			for _, col := range targetTable.Columns {
				projections = append(projections, col.ColumnName)
				if strings.EqualFold(col.ColumnName, derivedFK) || strings.EqualFold(col.FieldName, derivedFK) {
					fkColName = col.ColumnName
					fkFieldIndex = col.FieldIndex
					isFKCol = col.IsFK
				}
			}
			if len(fkFieldIndex) == 0 {
				continue
			}

			query := engine.dialect.BuildSelectIn(targetTable.FullTableName(), fkColName, projections, len(rootIDs))
			queryFragment, args := handleRelationFilters(ctx, rootIDs, targetTable, engine)
			if queryFragment != "" {
				query += queryFragment
			}
			rows, err := db.QueryContext(ctx, query, args...)
			if err != nil {
				return err
			}

			items, err := dmodelcore.WithRows(rows, targetTable)
			rows.Close()
			if err != nil {
				return err
			}

			var targetPkIdx []int
			for _, col := range targetTable.Columns {
				if col.IsPK {
					targetPkIdx = col.FieldIndex
					break
				}
			}

			childrenMap := make(map[uint64][]any)
			var unvisitedChildren []any

			for _, item := range items {
				vItem := reflect.ValueOf(item)
				if vItem.Kind() == reflect.Pointer {
					vItem = vItem.Elem()
				}

				if len(targetPkIdx) > 0 {
					childID := vItem.FieldByIndex(targetPkIdx).Uint()
					visitKey := fmt.Sprintf("%s:%d", targetTable.Type.Name(), childID)
					if !visited[visitKey] {
						visited[visitKey] = true
						unvisitedChildren = append(unvisitedChildren, item)
					}
				} else {
					unvisitedChildren = append(unvisitedChildren, item)
				}

				var fkVal uint64
				if isFKCol {
					fVal := vItem.FieldByIndex(fkFieldIndex)
					if fVal.IsValid() {
						if ent, ok := fVal.Interface().(core.EntityType); ok {
							fkVal = ent.GetId()
						} else {
							if fVal.Kind() == reflect.Pointer && !fVal.IsNil() {
								fVal = fVal.Elem()
							}
							if fVal.Kind() == reflect.Struct {
								if idField := fVal.FieldByName(core.ID_ATTR_NAME); idField.IsValid() && idField.CanUint() {
									fkVal = idField.Uint()
								}
							}
						}
					}
				} else {
					fkVal = vItem.FieldByIndex(fkFieldIndex).Uint()
				}
				if fkVal > 0 {
					childrenMap[fkVal] = append(childrenMap[fkVal], item)
				}
			}
			//end hydrate_depth_crud_fixes

			// Fix 2 & 3: Safely reflect exact struct slice type and avoid nil slices for JSON endpoints
			for rootID, fieldsToSet := range idToEntitiesMap {
				children := childrenMap[rootID] // Yields nil/empty if no children, guaranteeing an empty slice is made

				for _, fieldVal := range fieldsToSet {
					targetSliceType := fieldVal.Type()
					resSlice := reflect.MakeSlice(targetSliceType, 0, len(children))
					elemType := targetSliceType.Elem()

					for _, child := range children {
						cVal := reflect.ValueOf(child)

						// Dynamically match child value to the defined slice element type (pointer vs value)
						if elemType.Kind() != reflect.Pointer && cVal.Kind() == reflect.Pointer {
							cVal = cVal.Elem()
						} else if elemType.Kind() == reflect.Pointer && cVal.Kind() != reflect.Pointer {
							if cVal.CanAddr() {
								cVal = cVal.Addr()
							} else {
								ptr := reflect.New(cVal.Type())
								ptr.Elem().Set(cVal)
								cVal = ptr
							}
						}
						resSlice = reflect.Append(resSlice, cVal)
					}
					fieldVal.Set(resSlice)
				}
			}

			if depth > 1 && len(unvisitedChildren) > 0 {
				if err := hydrateRelations(ctx, db, schema, engine, unvisitedChildren, targetTable, depth-1, visited, allowRead); err != nil {
					return err
				}
			}

		case dmodelcore.BelongsTo:
			var fkFieldIndex []int
			for _, col := range table.Columns {
				if strings.EqualFold(col.ColumnName, rel.ForeignKey) || strings.EqualFold(col.FieldName, rel.ForeignKey) {
					fkFieldIndex = col.FieldIndex
					break
				}
			}
			if len(fkFieldIndex) == 0 {
				continue
			}

			var fkIDs []any
			fkIDSet := make(map[uint64]bool)
			idToEntityMap := make(map[uint64][]reflect.Value)

			for _, entity := range entities {
				v := reflect.ValueOf(entity)
				if v.Kind() == reflect.Pointer {
					v = v.Elem()
				}
				fieldVal := v.FieldByName(rel.FieldName)
				if !fieldVal.IsValid() || !fieldVal.CanSet() {
					continue
				}

				fkField := v.FieldByIndex(fkFieldIndex)
				if fkField.Kind() == reflect.Pointer && fkField.IsNil() {
					continue // nullable relation left empty
				}
				related := fkField.Interface()
				relatedEntity, ok := related.(core.EntityType)
				if !ok {
					return fmt.Errorf("%s doesn't hold %T", rel.FieldName, related)
				}
				fkID := relatedEntity.GetId()
				if fkID > 0 {
					if !fkIDSet[fkID] {
						fkIDSet[fkID] = true
						fkIDs = append(fkIDs, fkID)
					}
					idToEntityMap[fkID] = append(idToEntityMap[fkID], fieldVal)
				}
			}

			if len(fkIDs) == 0 {
				continue
			}

			// Tenant BelongsTo relation on tenanted objects does not hydrate Tenant or cascade into its users.
			// An ID-only reference stub suffices.
			if rel.RelatedToType == coremodel.TENANT_TYPE {
				for fkID, fieldsToSet := range idToEntityMap {
					stubVal := reflect.New(targetTable.Type)
					if col, ok := targetTable.GetColumn(core.ID_ATTR_NAME, ""); ok {
						stubVal.Elem().FieldByIndex(col.FieldIndex).SetUint(fkID)
					}
					for _, fieldVal := range fieldsToSet {
						if fieldVal.Kind() == reflect.Pointer {
							fieldVal.Set(stubVal)
						} else {
							fieldVal.Set(stubVal.Elem())
						}
					}
				}
				continue
			}

			var pkColName string
			var pkFieldIndex []int
			var projections []string
			for _, col := range targetTable.Columns {
				projections = append(projections, col.ColumnName)
				if col.IsPK {
					pkColName = col.ColumnName
					pkFieldIndex = col.FieldIndex
				}
			}
			if len(pkFieldIndex) == 0 {
				continue
			}

			query := engine.dialect.BuildSelectIn(targetTable.FullTableName(), pkColName, projections, len(fkIDs))
			//start hydrate_depth_crud_fixes
			queryFragment, args := handleRelationFilters(ctx, fkIDs, targetTable, engine)
			//end hydrate_depth_crud_fixes
			if queryFragment != "" {
				query += queryFragment
			}
			rows, err := db.QueryContext(ctx, query, args...)
			if err != nil {
				return err
			}

			items, err := dmodelcore.WithRows(rows, targetTable)
			rows.Close()
			if err != nil {
				return err
			}

			parentMap := make(map[uint64]any)
			var unvisitedParents []any

			for _, item := range items {
				vItem := reflect.ValueOf(item)
				if vItem.Kind() == reflect.Pointer {
					vItem = vItem.Elem()
				}

				pkVal := vItem.FieldByIndex(pkFieldIndex).Uint()
				visitKey := fmt.Sprintf("%s:%d", targetTable.Type.Name(), pkVal)
				if !visited[visitKey] {
					visited[visitKey] = true
					unvisitedParents = append(unvisitedParents, item)
				}

				parentMap[pkVal] = item
			}

			for fkID, fieldsToSet := range idToEntityMap {
				parent, ok := parentMap[fkID]
				if !ok {
					continue
				}
				for _, fieldVal := range fieldsToSet {
					parentVal := reflect.ValueOf(parent)
					if fieldVal.Kind() != reflect.Pointer {
						parentVal = parentVal.Elem()
					}
					fieldVal.Set(parentVal)
				}
			}

			if depth > 1 && len(unvisitedParents) > 0 {
				if err := hydrateRelations(ctx, db, schema, engine, unvisitedParents, targetTable, depth-1, visited, allowRead); err != nil {
					return err
				}
			}

		case dmodelcore.ManyToMany:
			//start hydrate_depth_crud_fixes
			var pkFieldIndex []int
			if col, ok := table.GetColumn(core.ID_ATTR_NAME, ""); ok {
				pkFieldIndex = col.FieldIndex
			}
			if len(pkFieldIndex) == 0 {
				continue
			}

			var rootIDs []any
			idToEntitiesMap := make(map[uint64][]reflect.Value)
			rootIDSet := make(map[uint64]bool)

			for _, entity := range entities {
				v := reflect.ValueOf(entity)
				if v.Kind() == reflect.Pointer {
					v = v.Elem()
				}
				fieldVal := v.FieldByName(rel.FieldName)
				if !fieldVal.IsValid() || !fieldVal.CanSet() {
					continue
				}

				rootID := v.FieldByIndex(pkFieldIndex).Uint()
				if rootID > 0 {
					if !rootIDSet[rootID] {
						rootIDs = append(rootIDs, rootID)
						rootIDSet[rootID] = true
					}
					idToEntitiesMap[rootID] = append(idToEntitiesMap[rootID], fieldVal)
				}
			}

			if len(rootIDs) == 0 {
				continue
			}

			fks := strings.Split(rel.ForeignKey, ",")
			var thisEntityFK, linkedFK string
			if len(fks) == 2 {
				thisEntityFK, linkedFK = strings.TrimSpace(fks[0]), strings.TrimSpace(fks[1])
			} else {
				thisEntityFK = dmodelcore.ToSnakeCase(table.TypeName + core.ID_ATTR_NAME)
				linkedFK = dmodelcore.ToSnakeCase(targetTable.TypeName + core.ID_ATTR_NAME)
			}

			bridgeTable := dmodelcore.FullTableName(table.SchemaName, dmodelcore.ToSnakeCase(rel.JoinTable))
			bridgeQuery := engine.dialect.BuildSelectIn(bridgeTable, thisEntityFK, []string{thisEntityFK, linkedFK}, len(rootIDs))
			bridgeArgs := append([]any{}, rootIDs...)
			var bridgeFilters []string
			if tenant, tok := core.GetValue(ctx, coremodel.TenantKey); tok && tenant.GetId() > 0 {
				tenantCol := dmodelcore.GetTenantColName()
				bridgeFilters = append(bridgeFilters, fmt.Sprintf("%s = %s", engine.dialect.QuoteIdentifier(tenantCol), engine.dialect.Placeholder(len(bridgeArgs)+1)))
				bridgeArgs = append(bridgeArgs, tenant.GetId())
			}
			if !core.IsIncludeDeleted(ctx) {
				bridgeFilters = append(bridgeFilters, fmt.Sprintf("%s = %s", engine.dialect.QuoteIdentifier(dmodelcore.ToSnakeCase(core.ACTIVE_ATTR_NAME)), engine.dialect.Placeholder(len(bridgeArgs)+1)))
				bridgeArgs = append(bridgeArgs, true)
			}
			if len(bridgeFilters) > 0 {
				bridgeQuery += " AND " + strings.Join(bridgeFilters, " AND ")
			}

			bRows, bErr := db.QueryContext(ctx, bridgeQuery, bridgeArgs...)
			if bErr != nil {
				return bErr
			}

			rootToLinkedIDs := make(map[uint64][]uint64)
			var allLinkedIDs []any
			linkedIDSet := make(map[uint64]bool)

			for bRows.Err() == nil && bRows.Next() {
				var pID, lID uint64
				if scanErr := bRows.Scan(&pID, &lID); scanErr != nil {
					bRows.Close()
					return scanErr
				}
				rootToLinkedIDs[pID] = append(rootToLinkedIDs[pID], lID)
				if !linkedIDSet[lID] {
					linkedIDSet[lID] = true
					allLinkedIDs = append(allLinkedIDs, lID)
				}
			}
			bRows.Close()

			if len(allLinkedIDs) == 0 {
				for _, fieldsToSet := range idToEntitiesMap {
					for _, fieldVal := range fieldsToSet {
						fieldVal.Set(reflect.MakeSlice(fieldVal.Type(), 0, 0))
					}
				}
				continue
			}

			var targetPkCol string
			var targetPkIdx []int
			var targetProjections []string
			for _, col := range targetTable.Columns {
				targetProjections = append(targetProjections, col.ColumnName)
				if col.IsPK {
					targetPkCol = col.ColumnName
					targetPkIdx = col.FieldIndex
				}
			}
			if len(targetPkIdx) == 0 {
				continue
			}

			targetQuery := engine.dialect.BuildSelectIn(targetTable.FullTableName(), targetPkCol, targetProjections, len(allLinkedIDs))
			targetFragment, targetArgs := handleRelationFilters(ctx, allLinkedIDs, targetTable, engine)
			if targetFragment != "" {
				targetQuery += targetFragment
			}

			tRows, tErr := db.QueryContext(ctx, targetQuery, targetArgs...)
			if tErr != nil {
				return tErr
			}

			tItems, tErr := dmodelcore.WithRows(tRows, targetTable)
			tRows.Close()
			if tErr != nil {
				return tErr
			}

			targetItemsMap := make(map[uint64]any)
			var unvisitedM2MChildren []any

			for _, tItem := range tItems {
				vItem := reflect.ValueOf(tItem)
				if vItem.Kind() == reflect.Pointer {
					vItem = vItem.Elem()
				}
				childID := vItem.FieldByIndex(targetPkIdx).Uint()
				visitKey := fmt.Sprintf("%s:%d", targetTable.Type.Name(), childID)
				if !visited[visitKey] {
					visited[visitKey] = true
					unvisitedM2MChildren = append(unvisitedM2MChildren, tItem)
				}
				targetItemsMap[childID] = tItem
			}

			for rootID, fieldsToSet := range idToEntitiesMap {
				linkedIDs := rootToLinkedIDs[rootID]
				for _, fieldVal := range fieldsToSet {
					targetSliceType := fieldVal.Type()
					resSlice := reflect.MakeSlice(targetSliceType, 0, len(linkedIDs))
					elemType := targetSliceType.Elem()

					for _, lID := range linkedIDs {
						if targetItem, ok := targetItemsMap[lID]; ok {
							cVal := reflect.ValueOf(targetItem)
							if elemType.Kind() != reflect.Pointer && cVal.Kind() == reflect.Pointer {
								cVal = cVal.Elem()
							} else if elemType.Kind() == reflect.Pointer && cVal.Kind() != reflect.Pointer {
								if cVal.CanAddr() {
									cVal = cVal.Addr()
								} else {
									ptr := reflect.New(cVal.Type())
									ptr.Elem().Set(cVal)
									cVal = ptr
								}
							}
							resSlice = reflect.Append(resSlice, cVal)
						}
					}
					fieldVal.Set(resSlice)
				}
			}

			if depth > 1 && len(unvisitedM2MChildren) > 0 {
				if err := hydrateRelations(ctx, db, schema, engine, unvisitedM2MChildren, targetTable, depth-1, visited, allowRead); err != nil {
					return err
				}
			}
			//end hydrate_depth_crud_fixes

		case dmodelcore.LinkedTo:
			var pkFieldIndex []int
			if col, ok := table.GetColumn(core.ID_ATTR_NAME, ""); ok {
				pkFieldIndex = col.FieldIndex
			}
			if len(pkFieldIndex) == 0 {
				continue
			}

			var rootIDs []any
			rootIDSet := make(map[uint64]bool)
			idToEntitiesMap := make(map[uint64][]reflect.Value)

			for _, entity := range entities {
				v := reflect.ValueOf(entity)
				if v.Kind() == reflect.Pointer {
					v = v.Elem()
				}
				fieldVal := v.FieldByName(rel.FieldName)
				if !fieldVal.IsValid() || !fieldVal.CanSet() {
					continue
				}

				rootID := v.FieldByIndex(pkFieldIndex).Uint()
				if rootID > 0 {
					if !rootIDSet[rootID] {
						rootIDs = append(rootIDs, rootID)
						rootIDSet[rootID] = true
					}
					idToEntitiesMap[rootID] = append(idToEntitiesMap[rootID], fieldVal)
				}
			}

			if len(rootIDs) == 0 {
				continue
			}

			parentTypeName := table.TypeName
			if _, _, qn := core.GetQualifiedName(table.Type); qn != "" {
				parentTypeName = qn
			}
			parentVersion := uint16(1)
			if table.Type != nil {
				inst := reflect.New(table.Type).Interface()
				if ent, ok := inst.(core.EntityType); ok {
					if v := ent.GetTypeVersion(); v != 0 {
						parentVersion = v
					}
				}
			}

			var entityIdColName, entityTypeColName, entityVerColName string
			var entityIdIdx []int
			var projections []string
			for _, col := range targetTable.Columns {
				projections = append(projections, col.ColumnName)
				if strings.EqualFold(col.ColumnName, "entity_id") || strings.EqualFold(col.FieldName, "EntityId") {
					entityIdColName = col.ColumnName
					entityIdIdx = col.FieldIndex
				}
				if strings.EqualFold(col.ColumnName, "entity_type_name") || strings.EqualFold(col.FieldName, "EntityTypeName") {
					entityTypeColName = col.ColumnName
				}
				if strings.EqualFold(col.ColumnName, "entity_type_version") || strings.EqualFold(col.FieldName, "EntityTypeVersion") {
					entityVerColName = col.ColumnName
				}
			}
			if len(entityIdIdx) == 0 || entityIdColName == "" || entityTypeColName == "" {
				continue
			}

			query := engine.dialect.BuildSelectIn(targetTable.FullTableName(), entityIdColName, projections, len(rootIDs))
			args := append([]any{}, rootIDs...)
			typePlaceholder := engine.dialect.Placeholder(len(args) + 1)
			typeFragment := fmt.Sprintf(" AND %s = %s", engine.dialect.QuoteIdentifier(entityTypeColName), typePlaceholder)
			args = append(args, parentTypeName)
			if entityVerColName != "" {
				verPlaceholder := engine.dialect.Placeholder(len(args) + 1)
				typeFragment += fmt.Sprintf(" AND %s = %s", engine.dialect.QuoteIdentifier(entityVerColName), verPlaceholder)
				args = append(args, parentVersion)
			}

			queryFragment, filterArgs := handleRelationFilters(ctx, args, targetTable, engine)
			query += typeFragment + queryFragment
			rows, err := db.QueryContext(ctx, query, filterArgs...)
			if err != nil {
				return err
			}

			items, err := dmodelcore.WithRows(rows, targetTable)
			rows.Close()
			if err != nil {
				return err
			}

			var targetPkIdx []int
			for _, col := range targetTable.Columns {
				if col.IsPK {
					targetPkIdx = col.FieldIndex
					break
				}
			}

			childrenMap := make(map[uint64][]any)
			var unvisitedChildren []any

			for _, item := range items {
				vItem := reflect.ValueOf(item)
				if vItem.Kind() == reflect.Pointer {
					vItem = vItem.Elem()
				}

				if len(targetPkIdx) > 0 {
					childID := vItem.FieldByIndex(targetPkIdx).Uint()
					visitKey := fmt.Sprintf("%s:%d", targetTable.Type.Name(), childID)
					if !visited[visitKey] {
						visited[visitKey] = true
						unvisitedChildren = append(unvisitedChildren, item)
					}
				} else {
					unvisitedChildren = append(unvisitedChildren, item)
				}

				fkVal := vItem.FieldByIndex(entityIdIdx).Uint()
				if fkVal > 0 {
					childrenMap[fkVal] = append(childrenMap[fkVal], item)
				}
			}

			for rootID, fieldsToSet := range idToEntitiesMap {
				children := childrenMap[rootID]

				for _, fieldVal := range fieldsToSet {
					targetSliceType := fieldVal.Type()
					resSlice := reflect.MakeSlice(targetSliceType, 0, len(children))
					elemType := targetSliceType.Elem()

					for _, child := range children {
						cVal := reflect.ValueOf(child)

						if elemType.Kind() != reflect.Pointer && cVal.Kind() == reflect.Pointer {
							cVal = cVal.Elem()
						} else if elemType.Kind() == reflect.Pointer && cVal.Kind() != reflect.Pointer {
							if cVal.CanAddr() {
								cVal = cVal.Addr()
							} else {
								ptr := reflect.New(cVal.Type())
								ptr.Elem().Set(cVal)
								cVal = ptr
							}
						}
						resSlice = reflect.Append(resSlice, cVal)
					}
					fieldVal.Set(resSlice)
				}
			}

			if depth > 1 && len(unvisitedChildren) > 0 {
				if err := hydrateRelations(ctx, db, schema, engine, unvisitedChildren, targetTable, depth-1, visited, allowRead); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// start hydrate_depth_crud_fixes
func handleRelationFilters(ctx context.Context, idValues []any, targetTable *dmodelcore.Table, engine *RepositoryEngine) (string, []any) {
	args := append([]any{}, idValues...)
	var fragments []string

	if targetTable.IsTenanted() {
		if tenant, tok := core.GetValue(ctx, coremodel.TenantKey); tok && tenant.GetId() > 0 {
			tenantCol := dmodelcore.GetTenantColName()
			fragments = append(fragments, fmt.Sprintf("%s = %s", engine.dialect.QuoteIdentifier(tenantCol), engine.dialect.Placeholder(len(args)+1)))
			args = append(args, tenant.GetId())
		}
	}

	if !core.IsIncludeDeleted(ctx) {
		if deletable, ok := reflect.New(targetTable.Type).Interface().(dmodelcore.IsDeletable); ok {
			if col, found := targetTable.GetColumn(deletable.GetActiveAttrName(), ""); found {
				fragments = append(fragments, fmt.Sprintf("%s = %s", engine.dialect.QuoteIdentifier(col.ColumnName), engine.dialect.Placeholder(len(args)+1)))
				args = append(args, true)
			}
		}
	}

	if len(fragments) > 0 {
		return " AND " + strings.Join(fragments, " AND "), args
	}
	return "", args
}

//end hydrate_depth_crud_fixes

func checkOptimisticLock(d Dialect, op SQLOperation, res sql.Result) error {
	if op.Model == nil || !strings.HasPrefix(strings.TrimSpace(op.Query), "UPDATE") {
		return nil
	}
	versioned, isVer := op.Model.(dmodelcore.IsVersioned)
	if !isVer {
		return nil
	}
	quotedVer := d.QuoteIdentifier(dmodelcore.ToSnakeCase(versioned.GetVersionAttrName()))
	_, wherePart, hasWhere := strings.Cut(op.Query, " WHERE ")
	if !hasWhere || !strings.Contains(wherePart, quotedVer+" =") {
		return nil
	}
	if rows, rerr := res.RowsAffected(); rerr == nil && rows == 0 {
		return core.AsErr(core.ErrUser, "optimistic concurrency conflict: record has been modified by another transaction")
	}
	return nil
}
