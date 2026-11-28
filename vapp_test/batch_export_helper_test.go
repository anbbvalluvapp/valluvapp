package vapp_test

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brianvoe/gofakeit/v7"
	"github.com/stretchr/testify/require"

	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/dmodels/coremodel"
	"valluvapp/dmodels/finrbankmodel"
	"valluvapp/dmodels/hcpayermodel"
	"valluvapp/dmodels/hcprovidermodel"
)

// OUTPUT controls how domain E2E tests persist generated data:
//   - "db"   (default): persist via HTTP APIs into PostgreSQL and run full API/DB assertions
//   - "csv"           : write batch-ready CSV files into tenants/deployments/<tenant>/batch/incoming
//   - "json"          : write batch-ready JSON files into tenants/deployments/<tenant>/batch/incoming
//
// Set either by changing this variable or via the OUTPUT environment variable (e.g. OUTPUT=csv).
var OUTPUT = "db"

// resolveOutputMode returns the validated output mode ("db", "csv", or "json"),
// preferring the OUTPUT environment variable over the package-level OUTPUT variable.
func resolveOutputMode(t *testing.T) string {
	t.Helper()
	raw := os.Getenv("VAPP_TEST_OUTPUT")
	if strings.TrimSpace(raw) == "" {
		raw = OUTPUT
	}
	mode := strings.ToLower(strings.TrimSpace(raw))
	if mode == "" {
		return "db"
	}
	switch mode {
	case "db", "csv", "json":
		return mode
	default:
		t.Fatalf("invalid OUTPUT mode %q (expected 'db', 'csv', or 'json')", raw)
		return "db"
	}
}

var batchExportMnemonics = map[string]map[string]string{
	"core": {
		"Tenant":             "t",
		"User":               "u",
		"Role":               "r",
		"UserGroup":          "ug",
		"UserPassword":       "up",
		"Attachment":         "att",
		"AttachmentContent":  "attc",
		"Address":            "addr",
		"ScopeGroup":         "sg",
		"UserRoleAssignment": "ura",
		"ReferenceData":      "ref",
		"Category":           "cat",
		"SubCategory":        "scat",
		"ServiceRequest":     "sr",
		"ServiceRequestNote": "srn",
		"Product":            "prd",
		"Rate":               "rt",
	},
	"hcpayer": {
		"Subscriber":       "s",
		"Dependent":        "d",
		"Claim":            "c",
		"ClaimLine":        "cl",
		"Authorization":    "a",
		"Policy":           "p",
		"PolicyBenefit":    "pb",
		"PolicyRateSheet":  "prs",
		"Enrollment":       "e",
		"EnrollmentMember": "em",
		"BrokerAgent":      "ba",
		"PremiumBill":      "prb",
	},
	"finrbank": {
		"Customer":           "c",
		"Account":            "a",
		"AccountPlan":        "p",
		"BankRateSheet":      "brs",
		"InterestRateLedger": "r",
		"Nominee":            "n",
		"SavingsDetail":      "sd",
		"DepositDetail":      "dd",
		"CreditDetail":       "cd",
		"RepaymentSchedule":  "rs",
		"Collateral":         "co",
		"TransactionLedger":  "tl",
	},
	"hcprovider": {
		"Patient":           "p",
		"Staff":             "st",
		"EpisodeOfCare":     "e",
		"Visit":             "v",
		"CourseOfTreatment": "c",
		"Order":             "o",
		"OrderItem":         "oi",
		"ServiceItem":       "si",
		"TreatmentPackage":  "tp",
		"PackageComponent":  "pc",
		"CareRateSheet":     "crs",
		"Admission":         "adm",
		"EncounterCoverage": "ecov",
		"EncounterCharge":   "echg",
	},
}

func resolveExportMnemonic(moduleName string, rt reflect.Type) (string, error) {
	rt = core.GetUnderlyingType(rt)
	if rt == nil {
		return "", fmt.Errorf("nil type for module %s", moduleName)
	}
	mod := strings.ToLower(strings.TrimSpace(moduleName))
	if modMap, ok := batchExportMnemonics[mod]; ok {
		if mnem, found := modMap[rt.Name()]; found {
			return mnem, nil
		}
	}
	if mod != "core" {
		if coreMap, ok := batchExportMnemonics["core"]; ok {
			if mnem, found := coreMap[rt.Name()]; found {
				return "core." + mnem, nil
			}
		}
	}
	return "", fmt.Errorf("no batch mnemonic mapping for %s.%s", moduleName, rt.Name())
}

// resolveBatchIncomingDir locates or creates tenants/deployments/<tenant>/batch/incoming
// (plus processing/finished/failed sibling folders) and returns its absolute path.
func resolveBatchIncomingDir(t *testing.T, tenantMnemonic string) string {
	t.Helper()
	var candidates []string
	if envDir := strings.TrimSpace(os.Getenv("VAPP_TENANT_DIR")); envDir != "" {
		candidates = append(candidates, filepath.Join(envDir, tenantMnemonic, "batch"))
	}
	candidates = append(candidates,
		filepath.Join("..", "..", "runtime", "tenants", tenantMnemonic, "batch"),
		filepath.Join("..", "runtime", "tenants", tenantMnemonic, "batch"),
	)
	var batchRoot string
	for _, c := range candidates {
		abs, err := filepath.Abs(c)
		if err != nil {
			continue
		}
		parent := filepath.Dir(abs)
		if _, err := os.Stat(parent); err == nil {
			batchRoot = abs
			break
		}
	}
	if batchRoot == "" {
		abs, err := filepath.Abs(candidates[0])
		require.NoError(t, err)
		batchRoot = abs
	}
	incomingDir := filepath.Join(batchRoot, "incoming")
	for _, sub := range []string{"incoming", "processing", "finished", "failed"} {
		require.NoError(t, os.MkdirAll(filepath.Join(batchRoot, sub), 0o755))
	}
	return incomingDir
}

type exportedRecord struct {
	Mnemonic string
	Entity   any
}

type exportedCSVRow struct {
	Mnemonic string
	Values   map[string]string
}

// batchExporter collects domain/governance aggregates in dependency order and writes
// batch-processor-compatible CSV or JSON files under tenants/deployments/<tenant>/batch/incoming.
type batchExporter struct {
	t           *testing.T
	tenant      string
	mode        string
	incomingDir string
	modOrder    []string
	byModule    map[string][]exportedRecord
}

func newBatchExporter(t *testing.T, tenantMnemonic, outputMode string) *batchExporter {
	t.Helper()
	return &batchExporter{
		t:           t,
		tenant:      tenantMnemonic,
		mode:        outputMode,
		incomingDir: resolveBatchIncomingDir(t, tenantMnemonic),
		byModule:    make(map[string][]exportedRecord),
	}
}

func (e *batchExporter) AddRecord(moduleName, mnemonic string, entity any) {
	if entity == nil {
		return
	}
	mod := strings.ToLower(strings.TrimSpace(moduleName))
	if _, exists := e.byModule[mod]; !exists {
		e.modOrder = append(e.modOrder, mod)
	}
	e.byModule[mod] = append(e.byModule[mod], exportedRecord{
		Mnemonic: strings.ToLower(strings.TrimSpace(mnemonic)),
		Entity:   entity,
	})
}

func (e *batchExporter) Flush() []string {
	e.t.Helper()
	var written []string
	baseTime := time.Now().UTC()
	for i, mod := range e.modOrder {
		records := e.byModule[mod]
		if len(records) == 0 {
			continue
		}
		// Ensure distinct monotonic timestamps without embedded hyphens (parseBatchFilename splits on '-').
		tWithOffset := baseTime.Add(time.Duration(i) * time.Second)
		ts := fmt.Sprintf("%s_%06d", tWithOffset.Format("20060102_150405"), tWithOffset.Nanosecond()/1000)
		if e.mode == "json" {
			p := e.writeModuleJSON(mod, ts, records)
			written = append(written, p)
		} else {
			p := e.writeModuleCSV(mod, ts, records)
			written = append(written, p)
		}
	}
	return written
}

func (e *batchExporter) writeModuleJSON(moduleName, ts string, records []exportedRecord) string {
	e.t.Helper()
	cleanRecords := make([]map[string]any, 0, len(records))
	for _, rec := range records {
		m := entityStructToCleanMap(reflect.ValueOf(rec.Entity), true)
		if m == nil {
			continue
		}
		m["_e"] = rec.Mnemonic
		cleanRecords = append(cleanRecords, m)
	}
	envelope := map[string]any{
		"module":  moduleName,
		"records": cleanRecords,
	}
	payload, err := json.MarshalIndent(envelope, "", "  ")
	require.NoError(e.t, err, "marshal JSON batch for module %s", moduleName)

	filePath := filepath.Join(e.incomingDir, fmt.Sprintf("%s-%s.json", moduleName, ts))
	require.NoError(e.t, os.WriteFile(filePath, payload, 0o644), "write batch JSON %s", filePath)
	e.t.Logf("Wrote batch JSON [%s]: %s (%d root records)", moduleName, filePath, len(cleanRecords))
	return filePath
}

func (e *batchExporter) writeModuleCSV(moduleName, ts string, records []exportedRecord) string {
	e.t.Helper()
	var rows []exportedCSVRow
	mnemOrder := make([]string, 0)
	colsByMnem := make(map[string]map[string]bool)

	for _, rec := range records {
		collectCSVRows(e.t, moduleName, rec.Mnemonic, reflect.ValueOf(rec.Entity), &rows, &mnemOrder, colsByMnem)
	}

	headersByMnem := make(map[string][]string, len(colsByMnem))
	for mnem, colSet := range colsByMnem {
		cols := make([]string, 0, len(colSet))
		for col := range colSet {
			cols = append(cols, col)
		}
		slices.Sort(cols)
		headersByMnem[mnem] = cols
	}

	filePath := filepath.Join(e.incomingDir, fmt.Sprintf("%s-%s.csv", moduleName, ts))
	f, err := os.OpenFile(filePath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	require.NoError(e.t, err, "create batch CSV %s", filePath)
	defer f.Close()

	w := csv.NewWriter(f)
	require.NoError(e.t, w.Write([]string{"#MODULE", moduleName}))
	for _, mnem := range mnemOrder {
		hdrRow := append([]string{"#HDR", mnem}, headersByMnem[mnem]...)
		require.NoError(e.t, w.Write(hdrRow))
	}
	for _, r := range rows {
		cols := headersByMnem[r.Mnemonic]
		line := make([]string, 1+len(cols))
		line[0] = r.Mnemonic
		for i, col := range cols {
			line[1+i] = r.Values[col]
		}
		require.NoError(e.t, w.Write(line))
	}
	w.Flush()
	require.NoError(e.t, w.Error(), "flush batch CSV %s", filePath)

	e.t.Logf("Wrote batch CSV [%s]: %s (%d total rows across %d entity types)", moduleName, filePath, len(rows), len(mnemOrder))
	return filePath
}

func isSystemControlledExportField(fieldName string) bool {
	norm := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(fieldName), "_", ""))
	switch norm {
	case "id", "createdat", "createdby", "lastupdatedat", "lastupdatedby",
		"version", "typename", "typeversion", "tenant", "tenantid",
		"active", "deactivatedon", "attachments":
		return true
	default:
		return false
	}
}

func isZeroPolymorphicField(fieldName string, fv reflect.Value) bool {
	switch fieldName {
	case "EntityTypeName":
		return fv.Kind() == reflect.String && strings.TrimSpace(fv.String()) == ""
	case "EntityTypeVersion":
		return (fv.Kind() == reflect.Uint16 || fv.Kind() == reflect.Uint || fv.Kind() == reflect.Uint64) && fv.Uint() == 0
	case "EntityId":
		return (fv.Kind() == reflect.Uint64 || fv.Kind() == reflect.Uint) && fv.Uint() == 0
	default:
		return false
	}
}

var timeReflectType = reflect.TypeFor[time.Time]()

func entityStructToCleanMap(v reflect.Value, omitZeroStructs bool) map[string]any {
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return nil
		}
		v = v.Elem()
	}
	if !v.IsValid() || v.Kind() != reflect.Struct {
		return nil
	}

	out := make(map[string]any)
	populateCleanMapFields(v, out, omitZeroStructs)
	if len(out) == 0 {
		return nil
	}
	return out
}

func populateCleanMapFields(v reflect.Value, out map[string]any, omitZeroStructs bool) {
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		sf := t.Field(i)
		if !sf.IsExported() {
			continue
		}
		fv := v.Field(i)
		if sf.Anonymous {
			emb := fv
			for emb.Kind() == reflect.Pointer {
				if emb.IsNil() {
					break
				}
				emb = emb.Elem()
			}
			if emb.IsValid() && emb.Kind() == reflect.Struct {
				populateCleanMapFields(emb, out, omitZeroStructs)
			}
			continue
		}
		if isSystemControlledExportField(sf.Name) || isZeroPolymorphicField(sf.Name, fv) {
			continue
		}

		val, include := exportValueForJSON(fv, omitZeroStructs)
		if include {
			out[sf.Name] = val
		}
	}
}

func exportValueForJSON(fv reflect.Value, omitZeroStructs bool) (any, bool) {
	if !fv.IsValid() {
		return nil, false
	}
	if fv.Kind() == reflect.Pointer {
		if fv.IsNil() {
			return nil, false
		}
		fv = fv.Elem()
	}
	if fv.Type() == timeReflectType {
		tm := fv.Interface().(time.Time)
		if tm.IsZero() {
			return nil, false
		}
		return tm.UTC().Format(time.RFC3339), true
	}
	if fv.Kind() == reflect.Map {
		if fv.IsNil() || fv.Len() == 0 {
			return nil, false
		}
		return fv.Interface(), true
	}
	if fv.Kind() == reflect.Slice {
		if fv.IsNil() || fv.Len() == 0 {
			return nil, false
		}
		elemType := fv.Type().Elem()
		for elemType.Kind() == reflect.Pointer {
			elemType = elemType.Elem()
		}
		if elemType.Kind() == reflect.Struct {
			items := make([]map[string]any, 0, fv.Len())
			for i := 0; i < fv.Len(); i++ {
				if item := entityStructToCleanMap(fv.Index(i), true); item != nil {
					items = append(items, item)
				}
			}
			if len(items) == 0 {
				return nil, false
			}
			return items, true
		}
		return fv.Interface(), true
	}
	if fv.Kind() == reflect.Struct {
		nested := entityStructToCleanMap(fv, omitZeroStructs)
		if nested == nil {
			return nil, false
		}
		return nested, true
	}
	if fv.Kind() == reflect.String && strings.TrimSpace(fv.String()) == "" {
		return nil, false
	}
	return fv.Interface(), true
}

func collectCSVRows(
	t *testing.T,
	moduleName string,
	mnem string,
	v reflect.Value,
	rows *[]exportedCSVRow,
	mnemOrder *[]string,
	colsByMnem map[string]map[string]bool,
) {
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return
		}
		v = v.Elem()
	}
	if !v.IsValid() || v.Kind() != reflect.Struct {
		return
	}

	flatVals := make(map[string]string)
	var childSlices []struct {
		mnem  string
		slice reflect.Value
	}

	var walkStruct func(sv reflect.Value, prefix string, isRoot bool)
	walkStruct = func(sv reflect.Value, prefix string, isRoot bool) {
		for sv.Kind() == reflect.Pointer {
			if sv.IsNil() {
				return
			}
			sv = sv.Elem()
		}
		if !sv.IsValid() || sv.Kind() != reflect.Struct {
			return
		}
		st := sv.Type()
		for i := 0; i < st.NumField(); i++ {
			sf := st.Field(i)
			if !sf.IsExported() {
				continue
			}
			fv := sv.Field(i)
			if sf.Anonymous {
				walkStruct(fv, prefix, isRoot)
				continue
			}
			if isSystemControlledExportField(sf.Name) || isZeroPolymorphicField(sf.Name, fv) {
				continue
			}

			path := sf.Name
			if prefix != "" {
				path = prefix + "." + sf.Name
			}

			unwrapped := fv
			if unwrapped.Kind() == reflect.Pointer {
				if unwrapped.IsNil() {
					continue
				}
				unwrapped = unwrapped.Elem()
			}

			if unwrapped.Type() == timeReflectType {
				tm := unwrapped.Interface().(time.Time)
				if !tm.IsZero() {
					flatVals[path] = tm.UTC().Format(time.RFC3339)
				}
				continue
			}

			if unwrapped.Kind() == reflect.Map {
				if !unwrapped.IsNil() && unwrapped.Len() > 0 {
					b, err := json.Marshal(unwrapped.Interface())
					require.NoError(t, err, "marshal map column %s", path)
					flatVals[path] = string(b)
				}
				continue
			}

			if unwrapped.Kind() == reflect.Slice {
				if !isRoot || unwrapped.Len() == 0 {
					continue
				}
				elemType := core.GetUnderlyingType(unwrapped.Type().Elem())
				if elemType != nil && elemType.Kind() == reflect.Struct {
					childMnem, err := resolveExportMnemonic(moduleName, elemType)
					require.NoError(t, err)
					childSlices = append(childSlices, struct {
						mnem  string
						slice reflect.Value
					}{mnem: childMnem, slice: unwrapped})
				}
				continue
			}

			if unwrapped.Kind() == reflect.Struct {
				if entityStructToCleanMap(unwrapped, true) != nil {
					walkStruct(unwrapped, path, false)
				}
				continue
			}

			if unwrapped.Kind() == reflect.String {
				str := unwrapped.String()
				if strings.TrimSpace(str) == "" {
					continue
				}
				flatVals[path] = str
				continue
			}

			flatVals[path] = fmt.Sprintf("%v", unwrapped.Interface())
		}
	}

	walkStruct(v, "", true)

	if _, exists := colsByMnem[mnem]; !exists {
		colsByMnem[mnem] = make(map[string]bool)
		*mnemOrder = append(*mnemOrder, mnem)
	}
	for col := range flatVals {
		colsByMnem[mnem][col] = true
	}

	*rows = append(*rows, exportedCSVRow{
		Mnemonic: mnem,
		Values:   flatVals,
	})

	for _, cs := range childSlices {
		for j := 0; j < cs.slice.Len(); j++ {
			collectCSVRows(t, moduleName, cs.mnem, cs.slice.Index(j), rows, mnemOrder, colsByMnem)
		}
	}
}

// exportFold3GovernanceToBatch emits Tenant Governance Roles, Users (+ Passwords & Role refs),
// UserGroups (+ Manager/Member refs), and Fan-Out/Fan-In ServiceRequests (+ Child SRs & Notes)
// into targetModule using "core.<mnem>" qualifiers and natural business keys so each domain file
// remains completely self-contained.
func exportFold3GovernanceToBatch(
	t *testing.T,
	exp *batchExporter,
	targetModule string,
	adminUserID string,
	staffUserID string,
	runTag string,
	rolePrefix string,
	opsRoleName string,
	leadRoleName string,
) {
	t.Helper()

	opsRole, err := dmodelcore.New(adminUserID, func(r *coremodel.Role) core.Err {
		r.Category = "OPERATIONS"
		r.Code = fmt.Sprintf("ROLE_%s_OPS_%s_%d", rolePrefix, runTag, gofakeit.Number(100, 999))
		r.Name = opsRoleName
		r.Description = gofakeit.Sentence(6)
		r.Since = realisticPastEffectiveSince()
		return nil
	})
	require.NoError(t, err)
	exp.AddRecord(targetModule, "core.r", opsRole)

	leadRole, err := dmodelcore.New(adminUserID, func(r *coremodel.Role) core.Err {
		r.Category = "MANAGEMENT"
		r.Code = fmt.Sprintf("ROLE_%s_MGT_%s_%d", rolePrefix, runTag, gofakeit.Number(100, 999))
		r.Name = leadRoleName
		r.Description = gofakeit.Sentence(6)
		r.Since = realisticPastEffectiveSince()
		return nil
	})
	require.NoError(t, err)
	exp.AddRecord(targetModule, "core.r", leadRole)

	opsRoleRef := &coremodel.Role{Code: opsRole.Code}
	leadRoleRef := &coremodel.Role{Code: leadRole.Code}

	makeUser := func(roles []*coremodel.Role, sex, state, country, city string) *coremodel.User {
		userPassword, fn, ln, userid, uerr := fakeUserAndPassword(adminUserID)
		require.Nil(t, uerr)
		addr, aerr := dmodelcore.New(adminUserID, func(a *coremodel.Address) core.Err {
			a.AddressType = "PRIMARY"
			a.IsPrimary = true
			a.AddressLine1 = gofakeit.Street()
			a.City = city
			a.State = state
			a.PostalCode = gofakeit.Zip()
			a.Country = country
			a.Since = realisticPastEffectiveSince()
			return nil
		})
		require.NoError(t, aerr)
		u, cerr := dmodelcore.New(adminUserID, func(usr *coremodel.User) core.Err {
			usr.UserId = userid
			usr.FirstName = fn
			usr.LastName = ln
			usr.Sex = sex
			usr.Email = gofakeit.Email()
			usr.PrimaryPhone = gofakeit.Phone()
			usr.Roles = roles
			usr.Addresses = []*coremodel.Address{addr}
			usr.Since = realisticPastEffectiveSince()
			usr.Passwords = []*coremodel.UserPassword{userPassword}
			return nil
		})
		require.NoError(t, cerr)
		exp.AddRecord(targetModule, "core.u", u)
		return u
	}

	managerUser := makeUser([]*coremodel.Role{leadRoleRef, opsRoleRef}, "F", "AL", "US", "Birmingham")
	memberUser1 := makeUser([]*coremodel.Role{opsRoleRef}, "M", "TN", "US", "Nashville")
	memberUser2 := makeUser([]*coremodel.Role{opsRoleRef}, "T", "DEL", "IN", "New Delhi")

	exportDomainRolesAndScopesToBatch(t, exp, targetModule, adminUserID, managerUser, memberUser1, memberUser2)

	mgrRef := &coremodel.User{UserId: managerUser.UserId}
	mem1Ref := &coremodel.User{UserId: memberUser1.UserId}
	mem2Ref := &coremodel.User{UserId: memberUser2.UserId}

	selfAssignGroup, err := dmodelcore.New(adminUserID, func(g *coremodel.UserGroup) core.Err {
		g.Code = fmt.Sprintf("GRP_TRIAGE_%s_%d", runTag, gofakeit.Number(100, 999))
		g.Name = fmt.Sprintf("%s Operations Triage Queue", gofakeit.Company())
		g.Description = "Operational triage queue for review and verification"
		g.AssignmentStrategy = coremodel.GroupStrategySelfAssign
		g.Manager = mgrRef
		g.Users = []*coremodel.User{mgrRef, mem1Ref, mem2Ref}
		g.Since = realisticPastEffectiveSince()
		return nil
	})
	require.NoError(t, err)
	exp.AddRecord(targetModule, "core.ug", selfAssignGroup)

	randomAssignGroup, err := dmodelcore.New(adminUserID, func(g *coremodel.UserGroup) core.Err {
		g.Code = fmt.Sprintf("GRP_URGENT_%s_%d", runTag, gofakeit.Number(100, 999))
		g.Name = fmt.Sprintf("%s Urgent Review Pool", gofakeit.Company())
		g.Description = "Automated random distribution pool for urgent escalations"
		g.AssignmentStrategy = coremodel.GroupStrategyRandom
		g.Manager = mgrRef
		g.Users = []*coremodel.User{mem1Ref, mem2Ref}
		g.Since = realisticPastEffectiveSince()
		return nil
	})
	require.NoError(t, err)
	exp.AddRecord(targetModule, "core.ug", randomAssignGroup)

	masterOpenedAt := time.Now().UTC().Add(-6 * time.Hour).Truncate(time.Second)
	grp1Ref := &coremodel.UserGroup{Code: selfAssignGroup.Code}
	grp2Ref := &coremodel.UserGroup{Code: randomAssignGroup.Code}

	srNote, noteErr := dmodelcore.New(staffUserID, func(n *coremodel.ServiceRequestNote) core.Err {
		n.NoteText = "Batch-ingested orchestration review request with blocking wave-1 subtasks."
		return nil
	})
	require.NoError(t, noteErr)

	mkChildSR := func(seq int, blocking bool, title string) *coremodel.ServiceRequest {
		ch, cerr := dmodelcore.New(staffUserID, func(sr *coremodel.ServiceRequest) core.Err {
			sr.RequestNumber = fmt.Sprintf("SR-FAN-%s-%d-%d", runTag, seq, gofakeit.Number(100, 999))
			sr.Title = title
			sr.Description = "Orchestrated sub-task created via batch export"
			sr.OpeningDate = masterOpenedAt.Add(time.Duration(seq) * time.Minute)
			sr.Kind = "TASK"
			sr.Status = "OPEN"
			sr.Severity = "MEDIUM"
			sr.Priority = "P2"
			sr.OrchestrationRole = "CHILD"
			sr.IsBlocking = blocking
			sr.SequenceOrder = seq
			sr.AssignedGroup = grp1Ref
			sr.AssignedUser = mem1Ref
			return nil
		})
		require.NoError(t, cerr)
		return ch
	}

	srMaster, srErr := dmodelcore.New(staffUserID, func(sr *coremodel.ServiceRequest) core.Err {
		sr.RequestNumber = fmt.Sprintf("SR-MST-%s-%d", runTag, gofakeit.Number(1000, 9999))
		sr.Title = fmt.Sprintf("%s Orchestrated Audit Case", rolePrefix)
		sr.Description = "Master orchestration work item with wave-1 blocking and wave-2 optional subtasks"
		sr.OpeningDate = masterOpenedAt
		sr.Kind = "CHANGE"
		sr.Status = "IN_PROGRESS"
		sr.Severity = "HIGH"
		sr.Priority = "P1"
		sr.OrchestrationRole = "MASTER"
		sr.CompletionPolicy = "ALL_BLOCKING"
		sr.AutoResolveStatus = "RESOLVED"
		sr.AssignedGroup = grp2Ref
		sr.AssignedUser = mgrRef
		sr.Children = []*coremodel.ServiceRequest{
			mkChildSR(1, true, "Wave-1 Primary Document & Eligibility Check"),
			mkChildSR(1, true, "Wave-1 Compliance & Risk Verification"),
			mkChildSR(2, false, "Wave-2 Optional Audit Summary"),
		}
		sr.Notes = []*coremodel.ServiceRequestNote{srNote}
		return nil
	})
	require.NoError(t, srErr)
	exp.AddRecord(targetModule, "core.sr", srMaster)
}

func makeTestAddress(t *testing.T, actor, addrType string, isPrimary bool, city, state, country string, since time.Time, till *time.Time) *coremodel.Address {
	t.Helper()
	addr, err := dmodelcore.New(actor, func(a *coremodel.Address) core.Err {
		a.AddressType = addrType
		a.IsPrimary = isPrimary
		a.AddressLine1 = gofakeit.Street()
		a.City = city
		a.State = state
		a.PostalCode = gofakeit.Zip()
		a.Country = country
		a.Since = since
		a.Till = till
		return nil
	})
	require.NoError(t, err)
	return addr
}

func exportDomainRolesAndScopesToBatch(
	t *testing.T,
	exp *batchExporter,
	targetModule, adminUserID string,
	managerUser, memberUser1, memberUser2 *coremodel.User,
) {
	t.Helper()
	todayUTC := time.Now().UTC().Truncate(24 * time.Hour)
	yrEnd := todayUTC.AddDate(1, 0, 0)
	longStart := todayUTC.AddDate(-5, 0, 0)
	midStart := todayUTC.AddDate(-3, 0, 0)
	yearStart := todayUTC.AddDate(-2, 0, 0)
	halfStart := todayUTC.AddDate(-1, 0, 0)
	qtrStart := todayUTC.AddDate(0, -6, 0)
	midEnd := todayUTC.AddDate(0, 6, 0)
	expiredEnd13m := todayUTC.AddDate(-1, -1, 0)
	expiredEnd12m := todayUTC.AddDate(-1, 0, 0)
	expiredEnd18m := todayUTC.AddDate(-1, -6, 0)

	mkRole := func(cat, code, name string) *coremodel.Role {
		r, err := dmodelcore.New(adminUserID, func(role *coremodel.Role) core.Err {
			role.Category = cat
			role.Code = code
			role.Name = name
			role.Since = longStart
			return nil
		})
		require.NoError(t, err)
		exp.AddRecord(targetModule, "core.r", r)
		return r
	}

	mkScope := func(kind, code, name string, parent *coremodel.ScopeGroup, states, branches, facilities string) *coremodel.ScopeGroup {
		sg, err := dmodelcore.New(adminUserID, func(s *coremodel.ScopeGroup) core.Err {
			s.Kind = kind
			s.Code = code
			s.Name = name
			if parent != nil {
				s.Parent = &coremodel.ScopeGroup{Code: parent.Code}
			}
			s.States = states
			s.Branches = branches
			s.Facilities = facilities
			s.Since = longStart
			return nil
		})
		require.NoError(t, err)
		exp.AddRecord(targetModule, "core.sg", sg)
		return sg
	}

	mkExtraBatchUser := func(suffix, sex, city, state, country string, roles []*coremodel.Role) *coremodel.User {
		fn, ln := gofakeit.FirstName(), gofakeit.LastName()
		uid := fmt.Sprintf("%s_%s_%s", targetModule, suffix, strings.ToLower(gofakeit.LetterN(4)))
		up, err := newUserPasswordForID(adminUserID, uid)
		require.Nil(t, err)
		addr := makeTestAddress(t, adminUserID, "PRIMARY", true, city, state, country, longStart, nil)
		u, cerr := dmodelcore.New(adminUserID, func(usr *coremodel.User) core.Err {
			usr.UserId = uid
			usr.FirstName = fn
			usr.LastName = ln
			usr.Sex = sex
			usr.Email = gofakeit.Email()
			usr.PrimaryPhone = gofakeit.Phone()
			usr.Roles = roles
			usr.Addresses = []*coremodel.Address{addr}
			usr.Since = longStart
			usr.Passwords = []*coremodel.UserPassword{up}
			return nil
		})
		require.NoError(t, cerr)
		exp.AddRecord(targetModule, "core.u", u)
		return u
	}

	mkGrant := func(u *coremodel.User, r *coremodel.Role, sg *coremodel.ScopeGroup, mode, states, branches, facilities string, since time.Time, till *time.Time) {
		ura, err := dmodelcore.New(adminUserID, func(a *coremodel.UserRoleAssignment) core.Err {
			a.User = &coremodel.User{UserId: u.UserId}
			a.Role = &coremodel.Role{Code: r.Code}
			if sg != nil {
				a.ScopeGroup = &coremodel.ScopeGroup{Code: sg.Code}
			}
			a.ScopeMode = mode
			a.States = states
			a.Branches = branches
			a.Facilities = facilities
			a.Since = since
			a.Till = till
			return nil
		})
		require.NoError(t, err)
		exp.AddRecord(targetModule, "core.ura", ura)
	}

	switch targetModule {
	case "hcpayer":
		rDir := mkRole("MANAGEMENT", "CLAIMS_DIRECTOR", "Claims Director")
		rSup := mkRole("OPERATIONS", "CLAIMS_SUPERVISOR", "Claims Supervisor")
		rAdj := mkRole("OPERATIONS", "CLAIMS_ADJUSTER", "Claims Adjuster")
		rCS := mkRole("OPERATIONS", "CS_MANAGER", "Customer Service Manager")
		rFin := mkRole("FINANCE", "FINANCE_ANALYST", "Finance Analyst")

		sgSouth := mkScope("REGION", "SOUTH", "South Region", nil, "AL,FL,GA,NC,SC,VA,TN", "", "")
		sgAtl := mkScope("SEABOARD", "ATLANTIC_SEABOARD", "Atlantic Seaboard", sgSouth, "AL,FL,GA,NC,SC,VA", "", "")
		sgWest := mkScope("REGION", "WEST_COAST", "West Coast Region", nil, "CA,WA,OR", "", "")

		expiredUser := mkExtraBatchUser("exp", "F", "Atlanta", "GA", "US", []*coremodel.Role{{Code: rAdj.Code}})
		oosUser := mkExtraBatchUser("oos", "M", "San Diego", "CA", "US", []*coremodel.Role{{Code: rSup.Code}})

		mkGrant(managerUser, rDir, sgAtl, coremodel.ScopeModeAny, "", "", "", midStart, nil)
		mkGrant(memberUser1, rSup, nil, coremodel.ScopeModeOps, "AL", "", "", yearStart, &midEnd)
		mkGrant(memberUser1, rCS, nil, coremodel.ScopeModeParty, "TN", "", "", halfStart, nil)
		mkGrant(memberUser2, rFin, sgSouth, coremodel.ScopeModeAny, "", "", "", midStart, nil)
		mkGrant(expiredUser, rAdj, sgSouth, coremodel.ScopeModeAny, "", "", "", longStart, &expiredEnd13m)
		mkGrant(oosUser, rSup, sgWest, coremodel.ScopeModeOps, "", "", "", yearStart, &yrEnd)

	case "hcprovider":
		rDir := mkRole("MANAGEMENT", "CLINICAL_DIRECTOR", "Clinical Director")
		rSup := mkRole("OPERATIONS", "WARD_SUPERVISOR", "Ward Supervisor")
		rClin := mkRole("CLINICAL", "CLINICIAN", "Attending Clinician")
		rFin := mkRole("FINANCE", "FINANCE_ANALYST", "Finance Analyst")

		sgAll := mkScope("REGION", "ALL_FACILITIES", "All Hospital Campuses", nil, "AL,TN,GA,DEL,MH", "", "DEL-MAIN,CHN-MAIN,AL-BHM")
		sgCardio := mkScope("AREA", "CARDIO_UNIT", "Cardiology Centers", sgAll, "TN,AL", "", "CHN-MAIN,AL-BHM")
		sgIndia := mkScope("REGION", "INDIA_CAMPUSES", "India Campuses", sgAll, "DEL,TN,MH", "", "DEL-MAIN,CHN-MAIN")
		sgWest := mkScope("AREA", "WEST_CAMPUS", "Bengaluru Campus", nil, "KA", "", "BLR-MAIN")

		expiredUser := mkExtraBatchUser("exp", "M", "Chennai", "TN", "IN", []*coremodel.Role{{Code: rSup.Code}})
		oosUser := mkExtraBatchUser("oos", "F", "Bengaluru", "KA", "IN", []*coremodel.Role{{Code: rClin.Code}})

		mkGrant(managerUser, rDir, sgAll, coremodel.ScopeModeAny, "", "", "", midStart, nil)
		mkGrant(memberUser1, rSup, sgCardio, coremodel.ScopeModeOps, "", "", "", halfStart, &midEnd)
		mkGrant(memberUser1, rClin, nil, coremodel.ScopeModeOps, "DEL", "", "DEL-MAIN", qtrStart, nil)
		mkGrant(memberUser2, rFin, sgIndia, coremodel.ScopeModeAny, "", "", "", yearStart, nil)
		mkGrant(expiredUser, rSup, sgAll, coremodel.ScopeModeOps, "", "", "", longStart, &expiredEnd18m)
		mkGrant(oosUser, rClin, sgWest, coremodel.ScopeModeOps, "", "", "", halfStart, &yrEnd)

	case "finrbank":
		rDir := mkRole("MANAGEMENT", "CS_DIRECTOR", "Customer Service Director")
		rSales := mkRole("OPERATIONS", "SALES_MANAGER", "Sales Manager")
		rCS := mkRole("OPERATIONS", "CS_MANAGER", "Customer Service Manager")
		rBr := mkRole("MANAGEMENT", "BRANCH_MANAGER", "Branch Manager")
		rFin := mkRole("FINANCE", "FINANCE_ANALYST", "Finance Analyst")

		sgNorth := mkScope("REGION", "NORTH_INDIA", "North Region", nil, "DEL,HR,PB,UP", "DEL-CP,DEL-SOUTH,GGN-HUB", "")
		sgArea1 := mkScope("AREA", "AREA1", "Area 1 (Delhi Metro)", sgNorth, "DEL", "DEL-CP,DEL-SOUTH", "")
		sgArea2 := mkScope("AREA", "AREA2", "Area 2 (NCR)", sgNorth, "HR,UP", "GGN-HUB", "")
		sgSouth := mkScope("REGION", "SOUTH_INDIA", "South Region", nil, "TN,KA", "CHN-ANN,BLR-MGR", "")

		expiredUser := mkExtraBatchUser("exp", "M", "New Delhi", "DEL", "IN", []*coremodel.Role{{Code: rBr.Code}})
		oosUser := mkExtraBatchUser("oos", "F", "Chennai", "TN", "IN", []*coremodel.Role{{Code: rSales.Code}})

		mkGrant(managerUser, rDir, sgNorth, coremodel.ScopeModeAny, "", "", "", longStart, nil)
		mkGrant(memberUser1, rSales, sgArea1, coremodel.ScopeModeAny, "", "", "", longStart, &midEnd)
		mkGrant(memberUser1, rCS, sgArea2, coremodel.ScopeModeAny, "", "", "", yearStart, nil)
		mkGrant(memberUser2, rFin, sgNorth, coremodel.ScopeModeAny, "", "", "", longStart, nil)
		mkGrant(expiredUser, rBr, sgArea1, coremodel.ScopeModeOps, "", "DEL-CP", "", longStart, &expiredEnd12m)
		mkGrant(oosUser, rSales, sgSouth, coremodel.ScopeModeAny, "", "", "", longStart, &yrEnd)
	}
}

// exportHCPayerBatchData constructs the Healthcare Payer domain and Core governance aggregates
// using natural-key references (zero DB IDs) and writes batch CSV/JSON files to incoming/.
func exportHCPayerBatchData(t *testing.T, tenantMnemonic, outputMode string) {
	t.Helper()
	_, tenantInput := resolveTenantConfigFileFor(t, tenantMnemonic, "Ayurarogyaishwaryadam P Ltd", "Ayush Care", "hcpayer")
	tenantMnemonic = tenantInput.Mnemonic
	runTag := fmt.Sprintf("B%d", time.Now().UTC().UnixNano()%1000000)
	staffUserID := tenantMnemonic + "s"
	exp := newBatchExporter(t, tenantMnemonic, outputMode)

	todayUTC := time.Now().UTC().Truncate(24 * time.Hour)
	policyMasterSince := todayUTC.AddDate(-3, 0, 0)
	policyMasterTill := todayUTC.AddDate(1, 0, 0)
	buzzword := gofakeit.BuzzWord()

	planConfigs := []struct {
		name        string
		deductible  float64
		coinsurance float64
		tier        string
		scope       string
	}{
		{buzzword + " Platinum Comprehensive Care HMO", 1000.0, 10.0, "PLATINUM", "FAMILY_FLOATER"},
		{buzzword + " Gold Preferred Provider Choice PPO", 2000.0, 15.0, "GOLD", "INDIVIDUAL"},
		{buzzword + " Silver Select Network Managed Care", 3500.0, 20.0, "SILVER", "FAMILY_FLOATER"},
		{buzzword + " Bronze High-Deductible Health Plan", 5000.0, 30.0, "BRONZE", "INDIVIDUAL"},
		{buzzword + " Senior Advantage Comprehensive Plan", 1500.0, 15.0, "SENIOR", "INDIVIDUAL"},
	}

	var policies []*hcpayermodel.Policy
	for i, cfg := range planConfigs {
		p := fakePolicy()
		p.PlanName = cfg.name
		p.MaxDeductible = cfg.deductible
		p.Coinsurance = cfg.coinsurance
		p.PlanTier = cfg.tier
		p.CoverageScope = cfg.scope
		p.TermDays = 365
		p.WaitingPeriodDays = uint16(15 + i*5)
		p.AnnualLimit = 500000.0 - float64(i)*50000.0
		p.OutOfPocketMax = cfg.deductible * 3.0
		p.Since = policyMasterSince.AddDate(0, 0, i*3)
		polTill := policyMasterTill.AddDate(0, 0, i*3)
		p.Till = &polTill
		p.Product = newCoreProduct(t, staffUserID, nil, fmt.Sprintf("POL-PRD-%s-%02d", runTag, i+1), cfg.name, "POLICY", "ACTIVE", true, false, p.Since, p.Till)

		ipdBen, berr1 := dmodelcore.New(staffUserID, func(b *hcpayermodel.PolicyBenefit) core.Err {
			b.BenefitCode = fmt.Sprintf("IPD-%02d", i+1)
			b.BenefitName = "Inpatient Hospitalization & Surgery"
			b.Category = "INPATIENT"
			b.SubLimit = ptrFloat64(250000.0)
			b.CoinsurancePct = ptrFloat64(cfg.coinsurance)
			b.RequiresPreAuth = true
			b.MaxUnitsPerTerm = ptrInt(30)
			b.Since = p.Since
			b.Till = p.Till
			return nil
		})
		require.NoError(t, berr1)
		opdBen, berr2 := dmodelcore.New(staffUserID, func(b *hcpayermodel.PolicyBenefit) core.Err {
			b.BenefitCode = fmt.Sprintf("OPD-%02d", i+1)
			b.BenefitName = "Outpatient Specialist Consultation"
			b.Category = "OUTPATIENT"
			b.SubLimit = ptrFloat64(25000.0)
			b.CopayAmount = ptrFloat64(35.0)
			b.CoinsurancePct = ptrFloat64(cfg.coinsurance)
			b.RequiresPreAuth = false
			b.MaxUnitsPerTerm = ptrInt(12)
			b.Since = p.Since
			b.Till = p.Till
			return nil
		})
		require.NoError(t, berr2)
		p.Benefits = []*hcpayermodel.PolicyBenefit{ipdBen, opdBen}

		baseRate := newCoreRate(t, staffUserID, nil, fmt.Sprintf("RATE-POL-%s-%02d-BASE", runTag, i+1), fmt.Sprintf("Annual Base Premium - %s", cfg.tier), "USD", 4800.0-float64(i)*400.0, 0, "PER_YEAR", 0, nil, nil, p.Since, p.Till)
		baseSheet, rerr := dmodelcore.New(staffUserID, func(rs *hcpayermodel.PolicyRateSheet) core.Err {
			rs.Rate = baseRate
			rs.CustomerTier = cfg.tier
			rs.CoverageScope = cfg.scope
			rs.AgeBandMin = ptrInt(18)
			rs.AgeBandMax = ptrInt(64)
			rs.DiscountPct = 10.0
			rs.RateScope = "BASE"
			rs.Since = p.Since
			rs.Till = p.Till
			return nil
		})
		require.NoError(t, rerr)
		p.RateSheets = []*hcpayermodel.PolicyRateSheet{baseSheet}

		if i == 0 {
			promoSince := todayUTC.AddDate(0, -1, 0)
			promoTill := todayUTC.AddDate(0, 2, 0)
			promoRate := newCoreRate(t, staffUserID, nil, fmt.Sprintf("RATE-POL-%s-01-PROMO", runTag), "Seasonal Open-Enrollment Special Rate", "USD", 4200.0, 0, "PER_YEAR", 100, ptrFloat64(2500.0), ptrFloat64(6000.0), promoSince, &promoTill)
			promoSheet, perr := dmodelcore.New(staffUserID, func(rs *hcpayermodel.PolicyRateSheet) core.Err {
				rs.Rate = promoRate
				rs.CustomerTier = "VIP"
				rs.CoverageScope = cfg.scope
				rs.DiscountPct = 15.0
				rs.DiscountAmount = 250.0
				rs.RateScope = "SPECIAL_PERIOD"
				rs.Since = promoSince
				rs.Till = &promoTill
				return nil
			})
			require.NoError(t, perr)
			p.RateSheets = append(p.RateSheets, promoSheet)
		}

		exp.AddRecord("hcpayer", "p", p)
		policies = append(policies, p)
	}

	var brokers []*hcpayermodel.BrokerAgent
	brokerSpecs := []struct {
		code    string
		agency  string
		channel string
		commPct float64
		state   string
	}{
		{fmt.Sprintf("BRK-%s-01", runTag), "Apex National Health Brokers", "BROKER", 12.5, "GA"},
		{fmt.Sprintf("BRK-%s-02", runTag), "Southern Shield Insurance Agency", "INDIVIDUAL_AGENT", 10.0, "AL"},
		{fmt.Sprintf("BRK-%s-03", runTag), "Atlantic Bancassurance Partners", "BANCASSURANCE", 7.5, "FL"},
	}
	for bIdx, bs := range brokerSpecs {
		agencyCopy := bs.agency
		lic := fmt.Sprintf("LIC-BRK-%s-%02d", runTag, bIdx+1)
		taxID := fmt.Sprintf("TAX-%s-%02d", runTag, bIdx+1)
		email := gofakeit.Email()
		phone := gofakeit.Phone()
		ba, bErr := dmodelcore.New(staffUserID, func(b *hcpayermodel.BrokerAgent) core.Err {
			b.AgentCode = bs.code
			b.FirstName = gofakeit.FirstName()
			b.LastName = gofakeit.LastName()
			b.Sex = gofakeit.RandomString([]string{"M", "F"})
			b.DateOfBirth = realisticBirthDate(28, 60)
			b.AgencyName = &agencyCopy
			b.Channel = bs.channel
			b.LicenseNumber = &lic
			b.TaxIdentifier = &taxID
			b.Email = &email
			b.Phone = &phone
			b.DefaultCommissionPct = bs.commPct
			b.Status = "ACTIVE"
			b.Since = policyMasterSince
			b.Till = &policyMasterTill
			b.Addresses = []*coremodel.Address{
				makeTestAddress(t, staffUserID, "PRIMARY", true, gofakeit.City(), bs.state, "US", policyMasterSince, &policyMasterTill),
			}
			return nil
		})
		require.NoError(t, bErr)
		exp.AddRecord("hcpayer", "ba", ba)
		brokers = append(brokers, ba)
	}

	for i, pol := range policies {
		subCount := gofakeit.Number(6, 10)
		for sIdx := 0; sIdx < subCount; sIdx++ {
			sub := fakeSubscriber()
			subState := gofakeit.RandomString([]string{"GA", "AL", "FL", "NY"})
			enrollmentStart := pol.Since.AddDate(0, 2+sIdx*3, gofakeit.IntRange(1, 20)).UTC().Truncate(24 * time.Hour)
			if !enrollmentStart.Before(todayUTC.AddDate(0, -2, 0)) {
				enrollmentStart = todayUTC.AddDate(0, -6, 0)
			}
			enrollmentEnd := enrollmentStart.AddDate(1, 0, 0)
			sub.Since = enrollmentStart
			sub.Till = &enrollmentEnd
			sub.Sex = gofakeit.RandomString([]string{"M", "F", "T"})
			sub.Addresses = []*coremodel.Address{
				makeTestAddress(t, staffUserID, "PRIMARY", true, gofakeit.City(), subState, "US", enrollmentStart, &enrollmentEnd),
			}

			enrCert := fmt.Sprintf("CERT-%s-%02d-%03d", runTag, i+1, sIdx+1)
			premAmt := 4800.0 - float64(i)*400.0
			attachBroker := (sIdx%3 != 2) && len(brokers) > 0
			var selectedBroker *hcpayermodel.BrokerAgent
			var commPctPtr, commAmtPtr *float64
			commPctVal := 0.0
			commAmtVal := 0.0
			commStatus := "NOT_APPLICABLE"
			if attachBroker {
				selectedBroker = brokers[(i+sIdx)%len(brokers)]
				commPctVal = selectedBroker.DefaultCommissionPct
				commAmtVal = premAmt * (commPctVal / 100.0)
				commPctPtr = ptrFloat64(commPctVal)
				commAmtPtr = ptrFloat64(commAmtVal)
				commStatus = "PAID"
			}

			enrollment, eerr := dmodelcore.New(staffUserID, func(e *hcpayermodel.Enrollment) core.Err {
				e.CertificateNumber = &enrCert
				e.Status = "ACTIVE"
				e.PremiumAmount = premAmt
				e.BillingFrequency = "ANNUAL"
				e.Policy = hcpayermodel.Policy{PolicyNumber: pol.PolicyNumber}
				if selectedBroker != nil {
					e.Broker = &hcpayermodel.BrokerAgent{AgentCode: selectedBroker.AgentCode}
					e.CommissionPct = commPctPtr
					e.CommissionAmount = commAmtPtr
				}
				e.Since = enrollmentStart
				e.Till = &enrollmentEnd
				return nil
			})
			require.NoError(t, eerr)
			if sIdx == 0 {
				emPrimary, emErr := dmodelcore.New(staffUserID, func(m *hcpayermodel.EnrollmentMember) core.Err {
					m.MemberRole = "PRIMARY"
					m.Since = enrollmentStart
					m.Till = &enrollmentEnd
					return nil
				})
				require.NoError(t, emErr)
				enrollment.Members = []*hcpayermodel.EnrollmentMember{emPrimary}
			}

			paidDate := enrollmentStart.AddDate(0, 0, 2)
			payMethod := "ACH"
			payRef := fmt.Sprintf("PAY-%s-%02d-%03d", runTag, i+1, sIdx+1)
			taxAmt := premAmt * 0.05
			netAmt := premAmt + taxAmt
			bill, billErr := dmodelcore.New(staffUserID, func(b *hcpayermodel.PremiumBill) core.Err {
				b.BillNumber = fmt.Sprintf("BILL-%s-%02d-%03d-01", runTag, i+1, sIdx+1)
				b.InstallmentNo = 1
				b.BillDate = enrollmentStart
				b.DueDate = enrollmentStart.AddDate(0, 0, 15)
				b.PeriodFrom = enrollmentStart
				b.PeriodTo = enrollmentEnd
				b.Currency = "USD"
				b.BasePremium = premAmt
				b.TaxAmount = taxAmt
				b.DiscountAmount = 0
				b.NetAmount = netAmt
				b.PaidAmount = netAmt
				b.PaidDate = &paidDate
				b.PaymentMethod = &payMethod
				b.PaymentRef = &payRef
				b.Status = "PAID"
				if selectedBroker != nil {
					b.Broker = &hcpayermodel.BrokerAgent{AgentCode: selectedBroker.AgentCode}
				}
				b.CommissionPct = commPctVal
				b.CommissionAmount = commAmtVal
				b.CommissionStatus = commStatus
				b.Subscriber = hcpayermodel.Subscriber{MemberNumber: sub.MemberNumber}
				b.Policy = hcpayermodel.Policy{PolicyNumber: pol.PolicyNumber}
				return nil
			})
			require.NoError(t, billErr)
			enrollment.PremiumBills = []*hcpayermodel.PremiumBill{bill}
			sub.Enrollments = []*hcpayermodel.Enrollment{enrollment}

			var subClaims []*hcpayermodel.Claim
			depCount := gofakeit.Number(2, 4)
			otherRel := []string{"SPOUSE", "CHILD", "DEPENDENT"}
			for k := 0; k < depCount; k++ {
				dep := fakeDependent()
				dep.Since = sub.Since
				dep.Till = sub.Till
				depState := subState
				if k == 0 {
					dep.Relationship = "SELF"
					dep.FirstName = sub.FirstName
					dep.LastName = sub.LastName
					dep.DateOfBirth = sub.DateOfBirth
					dep.Sex = sub.Sex
				} else {
					dep.Relationship = gofakeit.RandomString(otherRel)
					dep.DateOfBirth = realisticBirthDate(1, 50)
					dep.LastName = sub.LastName
					dep.Sex = gofakeit.RandomString([]string{"M", "F", "T"})
					depState = gofakeit.RandomString([]string{"TN", subState, "AL"})
				}
				dep.Addresses = []*coremodel.Address{
					makeTestAddress(t, staffUserID, "PRIMARY", true, gofakeit.City(), depState, "US", dep.Since, dep.Till),
				}

				numAuths := gofakeit.IntRange(2, 4)
				var firstAuthApprovedDate time.Time
				var firstAuthNumber string
				for aIdx := 0; aIdx < numAuths; aIdx++ {
					auth := fakeAuthorization()
					appDate := enrollmentStart.AddDate(0, 1, gofakeit.IntRange(1, 20)).UTC().Truncate(24 * time.Hour)
					expDate := appDate.AddDate(0, gofakeit.IntRange(2, 6), 0)
					auth.ProcedureCode = gofakeit.RandomString([]string{"99214", "99213", "99215", "99211"})
					auth.Status = gofakeit.RandomString([]string{"APPROVED", "PENDING"})
					auth.ApprovedDate = &appDate
					auth.ExpiryDate = &expDate
					estCost := gofakeit.Price(500, 3000)
					appAmt := estCost * 0.9
					auth.RequestedUnits = ptrInt(3)
					auth.ApprovedUnits = ptrInt(3)
					auth.EstimatedCost = &estCost
					auth.ApprovedAmount = &appAmt
					if sIdx == 0 && k == 0 && aIdx == 0 && pol.Product != nil {
						auth.Product = &coremodel.Product{
							ProductCode:    pol.Product.ProductCode,
							ProductVersion: pol.Product.ProductVersion,
						}
					}
					if aIdx == 0 {
						firstAuthApprovedDate = appDate
						firstAuthNumber = auth.AuthNumber
					}
					dep.Authorizations = append(dep.Authorizations, auth)
				}

				numClaims := gofakeit.IntRange(2, 4)
				for cIdx := 0; cIdx < numClaims; cIdx++ {
					claim := fakeClaim()
					svcDate := firstAuthApprovedDate.AddDate(0, 0, gofakeit.IntRange(2, 30)).UTC().Truncate(24 * time.Hour)
					if svcDate.After(todayUTC) {
						svcDate = todayUTC.AddDate(0, 0, -1)
					}
					claim.ServiceDate = svcDate
					claim.DiagnosisCode = gofakeit.RandomString([]string{"J06.9", "E11.9", "I10", "M54.5"})
					claim.TotalAmount = gofakeit.Price(100, 1500)
					claim.AllowedAmount = claim.TotalAmount * 0.95
					claim.DeductibleApplied = claim.TotalAmount * 0.05
					claim.CopayApplied = 25.0
					claim.CoinsuranceApplied = claim.TotalAmount * 0.10
					claim.PaidAmount = claim.TotalAmount * 0.8
					claim.ProviderName = ptrString("City General Hospital")
					claim.ServiceState = gofakeit.RandomString([]string{"AL", "GA", "TN", "FL"})
					claim.Status = gofakeit.RandomString([]string{"PAID", "PENDING", "PARTIAL"})
					claim.Subscriber = hcpayermodel.Subscriber{MemberNumber: sub.MemberNumber}
					claim.Dependent = hcpayermodel.Dependent{DependentNumber: dep.DependentNumber}
					if cIdx == 0 && firstAuthNumber != "" {
						claim.Authorization = &hcpayermodel.Authorization{AuthNumber: firstAuthNumber}
					}
					if i == 0 && sIdx == 0 && k == 0 && cIdx == 0 && len(pol.Benefits) > 0 {
						cl, clErr := dmodelcore.New(staffUserID, func(line *hcpayermodel.ClaimLine) core.Err {
							line.ProcedureCode = "99214"
							line.Description = "Outpatient consultation and diagnostic panel"
							line.Quantity = 1
							line.BilledAmount = claim.TotalAmount
							line.AllowedAmount = claim.AllowedAmount
							line.PaidAmount = claim.PaidAmount
							line.LineStatus = "APPROVED"
							line.Benefit = &hcpayermodel.PolicyBenefit{
								BenefitCode: pol.Benefits[0].BenefitCode,
								Policy:      &hcpayermodel.Policy{PolicyNumber: pol.PolicyNumber},
							}
							return nil
						})
						require.NoError(t, clErr)
						claim.Lines = []*hcpayermodel.ClaimLine{cl}
					}
					subClaims = append(subClaims, claim)
				}
				sub.Dependents = append(sub.Dependents, dep)
			}
			exp.AddRecord("hcpayer", "s", sub)
			for _, clm := range subClaims {
				exp.AddRecord("hcpayer", "c", clm)
			}
		}
	}

	exportFold3GovernanceToBatch(t, exp, "hcpayer", tenantMnemonic, staffUserID, runTag, "HCP", "Claims Operations Adjudicator", "Clinical Claims Lead")
	exp.Flush()
}

// exportFINRBankBatchData constructs the Retail Banking domain and Core governance aggregates
// using natural-key references (zero DB IDs) and writes batch CSV/JSON files to incoming/.
func exportFINRBankBatchData(t *testing.T, tenantMnemonic, outputMode string) {
	t.Helper()
	_, tenantInput := resolveTenantConfigFileFor(t, tenantMnemonic, "Selvam Mercantile Bank", "Selvam Bank", "finrbank")
	tenantMnemonic = tenantInput.Mnemonic
	runTag := fmt.Sprintf("B%d", time.Now().UTC().UnixNano()%1000000)
	staffUserID := tenantMnemonic + "s"
	exp := newBatchExporter(t, tenantMnemonic, outputMode)

	todayUTC := time.Now().UTC().Truncate(24 * time.Hour)
	planMasterSince := todayUTC.AddDate(-4, 0, 0)
	planMasterTill := todayUTC.AddDate(2, 0, 0)
	buzzword := gofakeit.BuzzWord()

	savType := finrbankmodel.AccountSavings
	chkType := finrbankmodel.AccountChecking
	tdType := finrbankmodel.AccountTermDeposit
	crdType := finrbankmodel.AccountCreditFacility

	planSpecs := []struct {
		mnemonic    string
		name        string
		acctType    *finrbankmodel.AccountType
		minOpen     float64
		minBal      float64
		preClosable bool
		penalty     float64
		minTerm     uint16
		maxTerm     uint16
		compounding finrbankmodel.Periodicity
		baseRatePct float64
		tier        string
	}{
		{fmt.Sprintf("SAV-PRM-%s", runTag), buzzword + " Sovereign Premier Savings Plan", &savType, 1000.0, 500.0, true, 0.0, 0, 3650, finrbankmodel.PeriodQuarterly, 4.25, "AFFLUENT"},
		{fmt.Sprintf("CHK-COR-%s", runTag), buzzword + " Commercial Current Checking Plan", &chkType, 2500.0, 1000.0, true, 0.0, 0, 3650, finrbankmodel.PeriodMonthly, 1.50, "CORPORATE"},
		{fmt.Sprintf("TDP-GLD-%s", runTag), buzzword + " Wealth Fixed Deposit 1Y-3Y Plan", &tdType, 5000.0, 5000.0, true, 1.00, 90, 1095, finrbankmodel.PeriodQuarterly, 6.75, "PRIVATE"},
		{fmt.Sprintf("CRD-HLN-%s", runTag), buzzword + " Prime Secured Credit & Mortgage Plan", &crdType, 0.0, 0.0, true, 2.00, 365, 3650, finrbankmodel.PeriodMonthly, 8.50, "AFFLUENT"},
	}

	var plans []*finrbankmodel.AccountPlan
	for i, ps := range planSpecs {
		planSince := planMasterSince.AddDate(0, i, 0)
		planTill := planMasterTill.AddDate(0, i, 0)
		histEnd := planSince.AddDate(0, 6, 0)

		irlHist, ierr1 := dmodelcore.New(staffUserID, func(r *finrbankmodel.InterestRateLedger) core.Err {
			r.InterestRate = ps.baseRatePct - 0.50
			r.MarginRate = 0.25
			r.Since = planSince
			r.Till = &histEnd
			return nil
		})
		require.NoError(t, ierr1)
		irlCurr, ierr2 := dmodelcore.New(staffUserID, func(r *finrbankmodel.InterestRateLedger) core.Err {
			r.InterestRate = ps.baseRatePct
			r.MarginRate = 0.50
			r.Since = histEnd
			r.Till = &planTill
			return nil
		})
		require.NoError(t, ierr2)

		baseRate := newCoreRate(t, staffUserID, nil, fmt.Sprintf("RATE-BNK-%s-%02d-BASE", runTag, i+1), fmt.Sprintf("Base Rate - %s", ps.name), "USD", 0, ps.baseRatePct, "PER_ANNUM", 10, ptrFloat64(ps.minOpen), nil, planSince, &planTill)
		baseSheet, bserr := dmodelcore.New(staffUserID, func(rs *finrbankmodel.BankRateSheet) core.Err {
			rs.Rate = baseRate
			rs.CustomerTier = ps.tier
			rs.MinBalance = ps.minBal
			rs.MaxBalance = ptrFloat64(1000000.0)
			rs.TenorDays = ptrUint16(ps.maxTerm)
			rs.MarginSpread = 0.25
			rs.RateScope = "INTEREST_BASE"
			rs.Since = planSince
			rs.Till = &planTill
			return nil
		})
		require.NoError(t, bserr)

		sheets := []*finrbankmodel.BankRateSheet{baseSheet}
		if i == 0 {
			promoSince := todayUTC.AddDate(0, -2, 0)
			promoTill := todayUTC.AddDate(0, 4, 0)
			promoRate := newCoreRate(t, staffUserID, nil, fmt.Sprintf("RATE-BNK-%s-01-SNR", runTag), "Senior Citizen Bonus Interest Rate", "USD", 0, ps.baseRatePct+0.75, "PER_ANNUM", 100, ptrFloat64(1000.0), ptrFloat64(500000.0), promoSince, &promoTill)
			promoSheet, pserr := dmodelcore.New(staffUserID, func(rs *finrbankmodel.BankRateSheet) core.Err {
				rs.Rate = promoRate
				rs.CustomerTier = "SENIOR_CITIZEN"
				rs.MinBalance = 1000.0
				rs.MaxBalance = ptrFloat64(500000.0)
				rs.DiscountPct = 25.0
				rs.MarginSpread = 0.75
				rs.RateScope = "SPECIAL_PERIOD"
				rs.Since = promoSince
				rs.Till = &promoTill
				return nil
			})
			require.NoError(t, pserr)
			sheets = append(sheets, promoSheet)
		}

		plan, perr := dmodelcore.New(staffUserID, func(p *finrbankmodel.AccountPlan) core.Err {
			p.Mnemonic = ps.mnemonic
			p.PlanName = ps.name
			p.AccountType = ps.acctType
			p.MinOpeningBalance = ps.minOpen
			p.MinimumBalance = ps.minBal
			p.PreClosable = ps.preClosable
			p.PreClosePenalty = ps.penalty
			p.MinimumTermDays = ps.minTerm
			p.MaximumTermDays = ps.maxTerm
			p.MarketSegments = coremodel.JSON{"segments": []string{ps.tier, "RETAIL"}}
			p.Cumulative = ps.compounding
			p.Since = planSince
			p.Till = &planTill
			p.Product = newCoreProduct(t, staffUserID, nil, fmt.Sprintf("BNK-PRD-%s-%02d", runTag, i+1), ps.name, "BANK_PLAN", "ACTIVE", true, false, planSince, &planTill)
			p.Rates = []*finrbankmodel.InterestRateLedger{irlHist, irlCurr}
			p.RateSheets = sheets
			return nil
		})
		require.NoError(t, perr)
		exp.AddRecord("finrbank", "p", plan)
		plans = append(plans, plan)
	}

	savPlan, chkPlan, tdPlan, crdPlan := plans[0], plans[1], plans[2], plans[3]
	for cIdx := 0; cIdx < 12; cIdx++ {
		custSince := planMasterSince.AddDate(0, cIdx*3, 5).UTC().Truncate(24 * time.Hour)
		custTill := custSince.AddDate(5, 0, 0)
		cust := fakeCustomer()
		cust.CIF = fmt.Sprintf("CIF-%s-%03d", runTag, cIdx+1)
		cust.Sex = gofakeit.RandomString([]string{"M", "F", "T"})
		cust.Since = custSince
		cust.Till = &custTill
		custState := gofakeit.RandomString([]string{"DEL", "HR", "PB", "UP", "MH"})
		branchCode := "DEL-CP"
		switch custState {
		case "DEL":
			if cIdx%2 == 1 {
				branchCode = "DEL-SOUTH"
			}
		case "HR", "UP", "PB":
			branchCode = "GGN-HUB"
		default:
			branchCode = "MUM-BKC"
		}
		cust.Addresses = []*coremodel.Address{
			makeTestAddress(t, staffUserID, "PRIMARY", true, gofakeit.City(), custState, "IN", custSince, &custTill),
		}

		acctSince := custSince.AddDate(0, 0, 2)
		acctTill := custTill
		primaryType := finrbankmodel.AccountSavings
		primaryPlanMnemonic := savPlan.Mnemonic
		if cIdx%3 == 1 {
			primaryType = finrbankmodel.AccountChecking
			primaryPlanMnemonic = chkPlan.Mnemonic
		}
		openBal := float64(5000 + cIdx*1500)
		acctNo := finrbankmodel.AccountNumberType(fmt.Sprintf("ACC-%s-%03d-01", runTag, cIdx+1))

		nom, nerr := dmodelcore.New(staffUserID, func(n *finrbankmodel.Nominee) core.Err {
			n.FirstName = gofakeit.FirstName()
			n.LastName = cust.LastName
			n.Sex = gofakeit.RandomString([]string{"M", "F", "T"})
			n.DateOfBirth = realisticBirthDate(20, 55)
			n.Email = gofakeit.Email()
			n.PhoneNumber = gofakeit.Phone()
			n.Relationship = "SPOUSE"
			n.Since = acctSince
			n.Till = &acctTill
			n.Addresses = []*coremodel.Address{
				makeTestAddress(t, staffUserID, "PRIMARY", true, gofakeit.City(), custState, "IN", acctSince, &acctTill),
			}
			return nil
		})
		require.NoError(t, nerr)

		acct, aerr := dmodelcore.New(staffUserID, func(a *finrbankmodel.Account) core.Err {
			a.AccountNumber = acctNo
			a.BranchCode = branchCode
			a.AccountType = primaryType
			a.Status = "ACTIVE"
			a.Currency = "USD"
			a.CurrentBalance = openBal
			a.AvailableBalance = openBal - 250.0
			a.HoldBalance = 250.0
			a.OperationMode = finrbankmodel.OpModeSingle
			a.Plan = &finrbankmodel.AccountPlan{Mnemonic: primaryPlanMnemonic}
			a.Instructions = "Electronic statements and real-time SMS alerts enabled"
			a.Nominees = []*finrbankmodel.Nominee{nom}
			a.Since = acctSince
			a.Till = &acctTill
			return nil
		})
		require.NoError(t, aerr)
		cust.Accounts = []*finrbankmodel.Account{acct}
		exp.AddRecord("finrbank", "c", cust)

		acctRef := &finrbankmodel.Account{AccountNumber: acctNo}
		if primaryType == finrbankmodel.AccountSavings {
			sd, sdErr := dmodelcore.New(staffUserID, func(s *finrbankmodel.SavingsDetail) core.Err {
				s.Account = acctRef
				s.OpeningBalance = openBal
				s.Since = acctSince
				s.Till = &acctTill
				return nil
			})
			require.NoError(t, sdErr)
			exp.AddRecord("finrbank", "sd", sd)
		}

		depDate := acctSince.AddDate(0, 0, 1)
		txnDep, tErr1 := dmodelcore.New(staffUserID, func(tl *finrbankmodel.TransactionLedger) core.Err {
			tl.Account = acctRef
			tl.TxnType = finrbankmodel.CreditTransaction
			tl.TxnCategory = finrbankmodel.DepositCategory
			tl.Amount = openBal
			tl.TransactionDate = depDate
			tl.IncomingDetails = "NEFT/ACH Initial Funding"
			tl.Narration = "Initial account opening deposit"
			tl.Details = "Verified KYC wire transfer"
			tl.RewardPoints = 100
			tl.Meta = coremodel.JSON{"channel": "BRANCH", "teller": staffUserID}
			tl.Since = depDate
			return nil
		})
		require.NoError(t, tErr1)
		exp.AddRecord("finrbank", "tl", txnDep)

		intDate := acctSince.AddDate(0, 3, 0)
		if intDate.After(todayUTC) {
			intDate = todayUTC.AddDate(0, 0, -5)
		}
		txnInt, tErr2 := dmodelcore.New(staffUserID, func(tl *finrbankmodel.TransactionLedger) core.Err {
			tl.Account = acctRef
			tl.TxnType = finrbankmodel.CreditTransaction
			tl.TxnCategory = finrbankmodel.InterestCategory
			tl.Amount = openBal * 0.0105
			tl.TransactionDate = intDate
			tl.IncomingDetails = "TREASURY_COMP_ENGINE"
			tl.Narration = "Quarterly interest payout"
			tl.Details = "Automated quarterly interest compounding"
			tl.RewardPoints = 25
			tl.Meta = coremodel.JSON{"channel": "SYSTEM", "period": "Q1"}
			tl.Since = intDate
			return nil
		})
		require.NoError(t, tErr2)
		exp.AddRecord("finrbank", "tl", txnInt)

		if cIdx < 3 {
			tdSince := custSince.AddDate(0, 1, 0)
			tdMaturity := tdSince.AddDate(1, 0, 0)
			tdPrincipal := 25000.0 + float64(cIdx)*10000.0
			tdAcctNo := finrbankmodel.AccountNumberType(fmt.Sprintf("ACC-TD-%s-%03d", runTag, cIdx+1))
			tdAcct, tdErr := dmodelcore.New(staffUserID, func(a *finrbankmodel.Account) core.Err {
				a.AccountNumber = tdAcctNo
				a.AccountType = finrbankmodel.AccountTermDeposit
				a.Status = "ACTIVE"
				if cIdx == 2 {
					a.Status = "CLOSED"
				}
				a.Currency = "USD"
				a.CurrentBalance = tdPrincipal
				a.HoldBalance = tdPrincipal
				a.OperationMode = finrbankmodel.OpModeSingle
				a.Plan = &finrbankmodel.AccountPlan{Mnemonic: tdPlan.Mnemonic}
				a.Instructions = "Auto-renew principal upon maturity unless instructed otherwise"
				a.Since = tdSince
				a.Till = &tdMaturity
				return nil
			})
			require.NoError(t, tdErr)
			exp.AddRecord("finrbank", "a", tdAcct)

			dd, ddErr := dmodelcore.New(staffUserID, func(d *finrbankmodel.DepositDetail) core.Err {
				d.Account = &finrbankmodel.Account{AccountNumber: tdAcctNo}
				d.ClosurePlan = &finrbankmodel.AccountPlan{Mnemonic: savPlan.Mnemonic}
				d.PrincipalAmount = tdPrincipal
				d.ExpectedMaturityAmount = tdPrincipal * 1.0675
				d.PartialWithdrawable = true
				d.Since = tdSince
				d.Till = &tdMaturity
				if cIdx == 2 {
					earlyClose := tdSince.AddDate(0, 4, 0)
					d.ClosedOn = &earlyClose
					d.ClosureReason = "Customer requested premature liquidity for property purchase"
				}
				return nil
			})
			require.NoError(t, ddErr)
			exp.AddRecord("finrbank", "dd", dd)

			crdSince := custSince.AddDate(0, 2, 0)
			crdTill := crdSince.AddDate(3, 0, 0)
			crdLimit := 120000.0
			crdAcctNo := finrbankmodel.AccountNumberType(fmt.Sprintf("ACC-CRD-%s-%03d", runTag, cIdx+1))
			crdAcct, crdErr := dmodelcore.New(staffUserID, func(a *finrbankmodel.Account) core.Err {
				a.AccountNumber = crdAcctNo
				a.AccountType = finrbankmodel.AccountCreditFacility
				a.Status = "ACTIVE"
				a.Currency = "USD"
				a.CurrentBalance = 95000.0
				a.AvailableBalance = 25000.0
				a.OperationMode = finrbankmodel.OpModeSingle
				a.Plan = &finrbankmodel.AccountPlan{Mnemonic: crdPlan.Mnemonic}
				a.Instructions = "Monthly EMI auto-debit linked to primary savings account"
				a.Since = crdSince
				a.Till = &crdTill
				return nil
			})
			require.NoError(t, crdErr)
			exp.AddRecord("finrbank", "a", crdAcct)

			col, colErr := dmodelcore.New(staffUserID, func(co *finrbankmodel.Collateral) core.Err {
				co.CollateralType = "RESIDENTIAL_PROPERTY"
				co.AssessedValue = crdLimit * 1.45
				co.Since = crdSince
				co.Till = &crdTill
				return nil
			})
			require.NoError(t, colErr)

			var schedules []*finrbankmodel.RepaymentSchedule
			for instNo := uint16(1); instNo <= 3; instNo++ {
				var dueDate time.Time
				var paidDate *time.Time
				var status string
				var paidAmt float64
				switch instNo {
				case 1:
					dueDate = todayUTC.AddDate(0, -2, 0)
					pd := dueDate.AddDate(0, 0, -1)
					paidDate, status, paidAmt = &pd, "PAID", 3850.0
				case 2:
					dueDate = todayUTC.AddDate(0, -1, 0)
					pd := dueDate
					paidDate, status, paidAmt = &pd, "PARTIAL", 2000.0
				case 3:
					dueDate = todayUTC.AddDate(0, 1, 0)
					status = "DUE"
				}
				sched, sErr := dmodelcore.New(staffUserID, func(rs *finrbankmodel.RepaymentSchedule) core.Err {
					rs.InstallmentNo = instNo
					rs.DueDate = dueDate
					rs.PrincipalDue = 3000.0
					rs.InterestDue = 800.0
					rs.FeeDue = 50.0
					rs.PaidAmount = paidAmt
					rs.PaidDate = paidDate
					rs.Status = status
					return nil
				})
				require.NoError(t, sErr)
				schedules = append(schedules, sched)
			}

			cd, cdErr := dmodelcore.New(staffUserID, func(c *finrbankmodel.CreditDetail) core.Err {
				c.Account = &finrbankmodel.Account{AccountNumber: crdAcctNo}
				c.FacilityType = finrbankmodel.CreditHousing
				c.SecuredType = finrbankmodel.Secured
				c.LimitAmount = crdLimit
				c.Since = crdSince
				c.Till = &crdTill
				c.CollateralItems = []*finrbankmodel.Collateral{col}
				c.Schedules = schedules
				return nil
			})
			require.NoError(t, cdErr)
			exp.AddRecord("finrbank", "cd", cd)
		}
	}

	exportFold3GovernanceToBatch(t, exp, "finrbank", tenantMnemonic, staffUserID, runTag, "BNK", "Credit & Treasury Operations Officer", "Branch & Risk Compliance Manager")
	exp.Flush()
}

// exportHCProviderBatchData constructs the Healthcare Provider domain and Core governance aggregates
// using natural-key references (zero DB IDs) and writes batch CSV/JSON files to incoming/.
func exportHCProviderBatchData(t *testing.T, tenantMnemonic, outputMode string) {
	t.Helper()
	_, tenantInput := resolveTenantConfigFileFor(t, tenantMnemonic, "Nalam Multispecialty Hospitals", "Nalam Hospitals", "hcprovider")
	tenantMnemonic = tenantInput.Mnemonic
	runTag := fmt.Sprintf("B%d", time.Now().UTC().UnixNano()%1000000)
	staffUserID := tenantMnemonic + "s"
	exp := newBatchExporter(t, tenantMnemonic, outputMode)

	todayUTC := time.Now().UTC().Truncate(24 * time.Hour)
	catalogSince := todayUTC.AddDate(-4, 0, 0)
	catalogTill := todayUTC.AddDate(2, 0, 0)
	buzzword := gofakeit.BuzzWord()

	svcSpecs := []struct {
		code       string
		name       string
		category   string
		dept       string
		cpt        string
		isSurgical bool
		unitPrice  float64
		uom        string
	}{
		{fmt.Sprintf("SVC-OPD-CRD-%s", runTag), buzzword + " Cardiology Specialist OPD Consultation", "OPD_CONSULT", "Cardiology", "99204", false, 180.0, "PER_VISIT"},
		{fmt.Sprintf("SVC-BED-PVT-%s", runTag), buzzword + " Private Suite Inpatient Room & Nursing", "BED_DAY", "Inpatient Ward", "0120", false, 450.0, "PER_DAY"},
		{fmt.Sprintf("SVC-SRG-CAB-%s", runTag), buzzword + " Coronary Angioplasty & Stent Placement", "SURGERY", "Cardiac Surgery", "92928", true, 6500.0, "PER_PROCEDURE"},
		{fmt.Sprintf("SVC-OTC-CRD-%s", runTag), buzzword + " Cardiac Cath Lab & OT Theatre Charge", "OT_CHARGE", "Cardiac Surgery", "0360", true, 1800.0, "PER_PROCEDURE"},
		{fmt.Sprintf("SVC-LAB-PNL-%s", runTag), buzzword + " Comprehensive Cardiac Troponin & Lipid Panel", "DIAGNOSTIC", "Pathology", "80061", false, 220.0, "PER_TEST"},
		{fmt.Sprintf("SVC-PHM-ANT-%s", runTag), buzzword + " Dual Antiplatelet & Statin Inpatient Regimen", "PHARMACY", "Pharmacy", "J3490", false, 95.0, "PER_COURSE"},
	}

	var svcItems []*hcprovidermodel.ServiceItem
	for i, ss := range svcSpecs {
		cpt := ss.cpt
		rate := newCoreRate(t, staffUserID, nil, fmt.Sprintf("RATE-SVC-%s-%02d", runTag, i+1), fmt.Sprintf("Standard Tariff - %s", ss.name), "USD", ss.unitPrice, 0, ss.uom, 10, nil, nil, catalogSince, &catalogTill)
		crs, crsErr := dmodelcore.New(staffUserID, func(c *hcprovidermodel.CareRateSheet) core.Err {
			c.Rate = rate
			c.CustomerTier = "STANDARD"
			c.PayerCategory = "INSURER"
			c.WardClass = "PRIVATE"
			c.DiscountPct = 5.0
			c.RateScope = "BASE"
			c.Since = catalogSince
			c.Till = &catalogTill
			return nil
		})
		require.NoError(t, crsErr)

		si, siErr := dmodelcore.New(staffUserID, func(s *hcprovidermodel.ServiceItem) core.Err {
			s.ServiceCode = ss.code
			s.ServiceName = ss.name
			s.ServiceCategory = ss.category
			s.Department = ss.dept
			s.StandardCode = &cpt
			s.IsSurgical = ss.isSurgical
			s.Since = catalogSince
			s.Till = &catalogTill
			s.Product = newCoreProduct(t, staffUserID, nil, fmt.Sprintf("HCP-SVC-%s-%02d", runTag, i+1), ss.name, "CLINICAL_SERVICE", "ACTIVE", true, false, catalogSince, &catalogTill)
			s.RateSheets = []*hcprovidermodel.CareRateSheet{crs}
			return nil
		})
		require.NoError(t, siErr)
		exp.AddRecord("hcprovider", "si", si)
		svcItems = append(svcItems, si)
	}

	pkgSpecs := []struct {
		code            string
		name            string
		setting         string
		supportsSurgery bool
		ward            string
		stayDays        uint16
		surgPrice       float64
		medPrice        float64
	}{
		{fmt.Sprintf("PKG-CRD-IPD-%s", runTag), buzzword + " Comprehensive Cardiac Intervention & Recovery Package", "IPD", true, "PRIVATE", 4, 9800.0, 3200.0},
		{fmt.Sprintf("PKG-DGN-DAY-%s", runTag), buzzword + " Executive Preventive Cardiology Daycare Package", "DAYCARE", false, "SEMI_PRIVATE", 1, 950.0, 950.0},
	}

	var pkgs []*hcprovidermodel.TreatmentPackage
	for i, ps := range pkgSpecs {
		pkg, pErr := dmodelcore.New(staffUserID, func(tp *hcprovidermodel.TreatmentPackage) core.Err {
			tp.PackageCode = ps.code
			tp.PackageName = ps.name
			tp.CareSetting = ps.setting
			tp.SupportsSurgery = ps.supportsSurgery
			tp.DefaultWardClass = ps.ward
			tp.IncludedStayDays = ps.stayDays
			tp.Since = catalogSince
			tp.Till = &catalogTill
			tp.Product = newCoreProduct(t, staffUserID, nil, fmt.Sprintf("HCP-PKG-%s-%02d", runTag, i+1), ps.name, "CARE_PACKAGE", "ACTIVE", true, false, catalogSince, &catalogTill)
			return nil
		})
		require.NoError(t, pErr)

		if i == 0 {
			compSpecs := []struct {
				svcIdx        int
				inclusionMode string
				chargeRule    string
				qty           float64
				seq           int
			}{
				{1, "ALWAYS_INCLUDED", "BUNDLED_INCLUDED", 4, 1},
				{2, "ONLY_WITH_SURGERY", "BUNDLED_INCLUDED", 1, 2},
				{3, "ONLY_WITH_SURGERY", "BUNDLED_INCLUDED", 1, 3},
				{4, "ALWAYS_INCLUDED", "INCLUDED_UP_TO_CAP", 2, 4},
				{5, "ONLY_WITHOUT_SURGERY", "BUNDLED_INCLUDED", 1, 5},
			}
			for _, cs := range compSpecs {
				pc, pcErr := dmodelcore.New(staffUserID, func(c *hcprovidermodel.PackageComponent) core.Err {
					c.ServiceItem = &hcprovidermodel.ServiceItem{ServiceCode: svcItems[cs.svcIdx].ServiceCode}
					c.InclusionMode = cs.inclusionMode
					c.ChargeRule = cs.chargeRule
					c.IncludedQty = cs.qty
					c.SequenceNo = cs.seq
					c.Since = catalogSince
					c.Till = &catalogTill
					return nil
				})
				require.NoError(t, pcErr)
				pkg.Components = append(pkg.Components, pc)
			}

			surgRate := newCoreRate(t, staffUserID, nil, fmt.Sprintf("RATE-PKG-%s-SRG", runTag), "Cardiac Package Rate (Surgical Path)", "USD", ps.surgPrice, 0, "PER_PACKAGE", 20, nil, nil, catalogSince, &catalogTill)
			surgSheet, ssErr := dmodelcore.New(staffUserID, func(c *hcprovidermodel.CareRateSheet) core.Err {
				c.Rate = surgRate
				c.CustomerTier = "GOLD"
				c.PayerCategory = "INSURER"
				c.WardClass = "PRIVATE"
				c.WithSurgery = ptrBool(true)
				c.DiscountPct = 10.0
				c.DiscountAmount = 300.0
				c.RateScope = "BASE"
				c.Since = catalogSince
				c.Till = &catalogTill
				return nil
			})
			require.NoError(t, ssErr)

			medRate := newCoreRate(t, staffUserID, nil, fmt.Sprintf("RATE-PKG-%s-MED", runTag), "Cardiac Package Rate (Medical Non-Surgical Path)", "USD", ps.medPrice, 0, "PER_PACKAGE", 20, nil, nil, catalogSince, &catalogTill)
			medSheet, msErr := dmodelcore.New(staffUserID, func(c *hcprovidermodel.CareRateSheet) core.Err {
				c.Rate = medRate
				c.CustomerTier = "STANDARD"
				c.PayerCategory = "INSURER"
				c.WardClass = "SEMI_PRIVATE"
				c.WithSurgery = ptrBool(false)
				c.DiscountPct = 5.0
				c.RateScope = "BASE"
				c.Since = catalogSince
				c.Till = &catalogTill
				return nil
			})
			require.NoError(t, msErr)
			pkg.RateSheets = []*hcprovidermodel.CareRateSheet{surgSheet, medSheet}
		}

		exp.AddRecord("hcprovider", "tp", pkg)
		pkgs = append(pkgs, pkg)
	}

	staffSpecs := []struct {
		role string
		spec string
	}{
		{"DOCTOR", "Interventional Cardiology"},
		{"DOCTOR", "Internal Medicine"},
		{"DOCTOR", "Cardiothoracic Surgery"},
		{"NURSE", "Cardiac ICU Nursing"},
		{"NURSE", "Outpatient Triage"},
	}
	var staffList []*hcprovidermodel.Staff
	for idx, stSpec := range staffSpecs {
		st := fakeStaff()
		st.StaffNumber = fmt.Sprintf("STF-%s-%02d", runTag, idx+1)
		st.Sex = gofakeit.RandomString([]string{"M", "F", "T"})
		st.Role = stSpec.role
		specCopy := stSpec.spec
		st.Specialization = &specCopy
		st.Since = catalogSince
		st.Till = &catalogTill
		exp.AddRecord("hcprovider", "st", st)
		staffList = append(staffList, st)
	}
	primaryDoc, surgeonDoc, icuNurse := staffList[0], staffList[2], staffList[3]

	for pIdx := 0; pIdx < 10; pIdx++ {
		patSince := todayUTC.AddDate(-3, pIdx*3, 0)
		patTill := patSince.AddDate(5, 0, 0)
		pat := fakePatient()
		pat.MRN = fmt.Sprintf("MRN-%s-%03d", runTag, pIdx+1)
		pat.Since = patSince
		pat.Till = &patTill
		patState := gofakeit.RandomString([]string{"DEL", "TN", "AL", "MH"})
		facilityCode := "DEL-MAIN"
		switch patState {
		case "TN":
			facilityCode = "CHN-MAIN"
		case "AL":
			facilityCode = "AL-BHM"
		}
		if pIdx == 9 {
			// Exercise nullable Person fields for an unidentified/unconscious ER admission
			pat.FirstName = ""
			pat.LastName = ""
			pat.Sex = ""
			pat.DateOfBirth = time.Time{}
		} else {
			pat.Sex = gofakeit.RandomString([]string{"M", "F", "T"})
			pat.Addresses = []*coremodel.Address{
				makeTestAddress(t, staffUserID, "PRIMARY", true, gofakeit.City(), patState, "IN", patSince, &patTill),
			}
		}

		epSince := todayUTC.AddDate(0, 0, -(360 - pIdx*35))
		var epTill *time.Time
		epStatus := "ACTIVE"
		if pIdx%2 == 0 {
			et := epSince.AddDate(0, 0, 10)
			epTill = &et
			epStatus = "COMPLETED"
		}
		complaint := "Exertional angina and shortness of breath requiring cardiac evaluation"
		ep, epErr := dmodelcore.New(staffUserID, func(e *hcprovidermodel.EpisodeOfCare) core.Err {
			e.ChiefComplaint = &complaint
			e.Status = epStatus
			e.Since = epSince
			e.Till = epTill
			return nil
		})
		require.NoError(t, epErr)

		visitNo := fmt.Sprintf("VST-%s-%03d", runTag, pIdx+1)
		vitals := "BP: 138/88 mmHg, HR: 84 bpm, SpO2: 98%"
		notes := "ECG shows mild ST changes; diagnostic troponin/lipid panel ordered."
		inst := "Fasting blood sample drawn in outpatient phlebotomy"
		oi, oiErr := dmodelcore.New(staffUserID, func(item *hcprovidermodel.OrderItem) core.Err {
			item.ItemName = svcItems[4].ServiceName
			item.Category = "PATHOLOGY"
			item.Instructions = &inst
			item.Quantity = 1
			item.DeliveredQty = 1
			item.ServiceItem = &hcprovidermodel.ServiceItem{ServiceCode: svcItems[4].ServiceCode}
			item.Since = epSince
			return nil
		})
		require.NoError(t, oiErr)

		ord, oErr := dmodelcore.New(staffUserID, func(o *hcprovidermodel.Order) core.Err {
			o.OrderType = "LAB"
			o.Status = "COMPLETED"
			o.Priority = "URGENT"
			o.Doctor = &hcprovidermodel.Staff{StaffNumber: primaryDoc.StaffNumber}
			o.Items = []*hcprovidermodel.OrderItem{oi}
			o.Since = epSince
			return nil
		})
		require.NoError(t, oErr)

		opdChg, chgErr := dmodelcore.New(staffUserID, func(c *hcprovidermodel.EncounterCharge) core.Err {
			c.ServiceItem = &hcprovidermodel.ServiceItem{ServiceCode: svcItems[0].ServiceCode}
			c.ChargeDate = epSince.Add(10 * time.Hour)
			c.Quantity = 1
			c.UnitPrice = 180.0
			c.GrossAmount = 180.0
			c.DiscountAmount = 9.0
			c.InsurerPayableAmount = 136.80
			c.PatientPayableAmount = 34.20
			c.BillableStatus = "SETTLED"
			return nil
		})
		require.NoError(t, chgErr)

		vst, vErr := dmodelcore.New(staffUserID, func(v *hcprovidermodel.Visit) core.Err {
			v.VisitNumber = &visitNo
			v.FacilityCode = facilityCode
			v.Setting = "OPD"
			v.Status = "COMPLETED"
			v.VisitType = "Initial Specialist Consultation"
			v.Vitals = &vitals
			v.Notes = &notes
			v.PrimaryDoctor = &hcprovidermodel.Staff{StaffNumber: primaryDoc.StaffNumber}
			v.ServiceItem = &hcprovidermodel.ServiceItem{ServiceCode: svcItems[0].ServiceCode}
			v.AttendedBy = []*hcprovidermodel.Staff{
				{StaffNumber: primaryDoc.StaffNumber},
				{StaffNumber: icuNurse.StaffNumber},
			}
			v.Orders = []*hcprovidermodel.Order{ord}
			v.Charges = []*hcprovidermodel.EncounterCharge{opdChg}
			v.Since = epSince
			v.Till = epTill
			return nil
		})
		require.NoError(t, vErr)
		ep.Visits = []*hcprovidermodel.Visit{vst}
		pat.EpisodesOfCare = []*hcprovidermodel.EpisodeOfCare{ep}

		if pIdx < 4 {
			admittedAt := epSince.AddDate(0, 0, 1).Add(9 * time.Hour)
			withSurgery := pIdx < 2
			admStatus := "DISCHARGED"
			var dischargedAt *time.Time
			if pIdx%2 == 0 {
				dt := admittedAt.AddDate(0, 0, 4).Add(5 * time.Hour)
				dischargedAt = &dt
			} else {
				admStatus = "ADMITTED"
			}
			bedNo := fmt.Sprintf("PVT-40%d", pIdx+1)
			preAuthNo := fmt.Sprintf("PA-AYUSH-%s-%02d", runTag, pIdx+1)
			admNo := fmt.Sprintf("ADM-%s-%03d", runTag, pIdx+1)
			approvedAmt := 3000.0
			if withSurgery {
				approvedAmt = 9500.0
			}

			ecov, ecErr := dmodelcore.New(staffUserID, func(ec *hcprovidermodel.EncounterCoverage) core.Err {
				ec.PayerName = "Ayush Care Health Insurance"
				ec.PolicyNumber = fmt.Sprintf("POL-AYU-00%d", pIdx+1)
				ec.MemberNumber = fmt.Sprintf("MBR-AYU-00%d", pIdx+1)
				ec.PreAuthNumber = &preAuthNo
				ec.ApprovedAmount = approvedAmt
				ec.VerificationStatus = "PREAUTH_APPROVED"
				ec.Since = epSince.AddDate(0, 0, 1)
				ec.Till = epTill
				return nil
			})
			require.NoError(t, ecErr)

			ipdSvcIdx := 1
			gross := 1800.0
			if withSurgery {
				ipdSvcIdx = 2
				gross = 6500.0
			}
			ipdChg, icErr := dmodelcore.New(staffUserID, func(c *hcprovidermodel.EncounterCharge) core.Err {
				c.ServiceItem = &hcprovidermodel.ServiceItem{ServiceCode: svcItems[ipdSvcIdx].ServiceCode}
				c.ChargeDate = admittedAt.Add(24 * time.Hour)
				c.Quantity = 1
				c.UnitPrice = gross
				c.GrossAmount = gross
				c.PackageCoveredAmount = gross * 0.85
				c.InsurerPayableAmount = gross * 0.80
				c.PatientPayableAmount = gross * 0.05
				c.BillableStatus = "INCLUDED_IN_PACKAGE"
				return nil
			})
			require.NoError(t, icErr)

			adm, admErr := dmodelcore.New(staffUserID, func(a *hcprovidermodel.Admission) core.Err {
				a.AdmissionNumber = admNo
				a.FacilityCode = facilityCode
				a.AdmissionType = "ELECTIVE"
				a.Status = admStatus
				a.WithSurgery = withSurgery
				a.WardClass = "PRIVATE"
				a.BedNumber = &bedNo
				a.AdmittedAt = admittedAt
				a.DischargedAt = dischargedAt
				a.AttendingDoctor = &hcprovidermodel.Staff{StaffNumber: surgeonDoc.StaffNumber}
				a.TreatmentPackage = &hcprovidermodel.TreatmentPackage{PackageCode: pkgs[0].PackageCode}
				a.Coverages = []*hcprovidermodel.EncounterCoverage{ecov}
				a.Charges = []*hcprovidermodel.EncounterCharge{ipdChg}
				a.Since = epSince.AddDate(0, 0, 1)
				a.Till = epTill
				return nil
			})
			require.NoError(t, admErr)
			pat.Admissions = []*hcprovidermodel.Admission{adm}

			cotDesc := "Inpatient cardiac intervention and post-procedure telemetry monitoring"
			cot, cotErr := dmodelcore.New(staffUserID, func(c *hcprovidermodel.CourseOfTreatment) core.Err {
				c.TreatmentName = pkgs[0].PackageName
				c.Description = &cotDesc
				c.Status = "Active"
				c.TreatmentPackage = &hcprovidermodel.TreatmentPackage{PackageCode: pkgs[0].PackageCode}
				c.Admission = &hcprovidermodel.Admission{AdmissionNumber: admNo}
				c.Since = adm.Since
				c.Till = adm.Till
				return nil
			})
			require.NoError(t, cotErr)
			pat.CoursesOfTreatment = []*hcprovidermodel.CourseOfTreatment{cot}
		}

		exp.AddRecord("hcprovider", "p", pat)
	}

	exportFold3GovernanceToBatch(t, exp, "hcprovider", tenantMnemonic, staffUserID, runTag, "PRV", "Clinical Care & Billing Coordinator", "Chief Medical Superintendent")
	exp.Flush()
}
