package excel

import (
	"archive/zip"
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/xuri/excelize/v2"

	"github.com/gtl-gh/go-fast-dev/treex"
)

func TestFormulaDictAndBigIntCompat(t *testing.T) {
	if SanitizeExcelFormula("=SUM(A1)") != "'=SUM(A1)" || SanitizeExcelFormula("+1") != "'+1" {
		t.Fatalf("formula injection not escaped")
	}
	if SanitizeExcelFormula("normal") != "normal" {
		t.Fatalf("normal string altered")
	}
	if len([]rune(SanitizeSheetName(strings.Repeat("中", 40)))) > 31 {
		t.Fatalf("sheet name not truncated to 31 runes")
	}

	// 多值字典必须全量转换而非首轮匹配即返回。
	dc := NewDictCache(func(dictType string) (map[string]string, error) {
		return map[string]string{"1": "男", "2": "女", "3": "未知"}, nil
	})
	lbl, err := dc.ToLabel("sex", "1,2")
	if err != nil || lbl != "男,女" {
		t.Fatalf("multi-value ToLabel failed: %q err=%v", lbl, err)
	}
	val, err := dc.ToValue("sex", "女,1")
	_ = val
	if err == nil {
		t.Fatalf("expected unknown label error")
	}
	valOK, err := dc.ToValue("sex", "女,男")
	if err != nil || valOK != "2,1" {
		t.Fatalf("multi-value ToValue failed: %q err=%v", valOK, err)
	}

	// 大整数兼容。
	if n, err := ParseBigIntCompat("123456789012345"); err != nil || n != 123456789012345 {
		t.Fatalf("ParseBigIntCompat failed: %d err=%v", n, err)
	}

	// 树形字典路径映射。
	type item struct {
		ID   int64
		PID  int64
		Name string
	}
	roots, _ := treex.Build([]item{{1, 0, "A"}, {2, 1, "B"}}, treex.Config[item, int64]{
		GetID: func(i item) int64 { return i.ID }, GetParentID: func(i item) int64 { return i.PID },
	})
	id, ok := TreeDictPathToID(roots, "/", func(i item) string { return i.Name }, "A/B")
	if !ok || id != 2 {
		t.Fatalf("TreeDictPathToID failed: id=%d ok=%v", id, ok)
	}

	h := make(http.Header)
	ApplyDownloadHeaders(h, "报表.xlsx", "")
	if h.Get("Access-Control-Expose-Headers") != "Content-Disposition" {
		t.Fatalf("missing Expose-Headers")
	}
}

func TestStreamExportImportReportCascadeAndTemplateSecurity(t *testing.T) {
	cols := []Column{
		{Field: "dept", Header: "部门", Required: true, Comment: "必填"},
		{Field: "city", Header: "城市"},
		{Field: "name", Header: "姓名"},
		{Field: "secret", Header: "隐藏"},
	}

	// 1. 流式导出 + 流式导入回读。
	var buf bytes.Buffer
	written, err := StreamExport(&buf, StreamExportOptions{
		SheetName:     "Users/2026",
		Columns:       cols,
		ExcludeFields: []string{"secret"},
		FetchPage: func(page int) ([]map[string]any, error) {
			if page > 1 {
				return nil, nil
			}
			return []map[string]any{
				{"dept": "研发", "city": "北京", "name": "=cmd|' /C calc'!A0"},
			}, nil
		},
	})
	if err != nil || written != 1 {
		t.Fatalf("StreamExport failed: written=%d err=%v", written, err)
	}
	var readRows [][]string
	errs, err := StreamImport(bytes.NewReader(buf.Bytes()), StreamImportOptions{
		HandleRow: func(rowNum int, headers, values []string) []RowError {
			readRows = append(readRows, values)
			return nil
		},
	})
	if err != nil || len(errs) != 0 || len(readRows) != 1 {
		t.Fatalf("StreamImport failed: rows=%v errs=%v err=%v", readRows, errs, err)
	}
	if !strings.HasPrefix(readRows[0][2], "'=cmd") {
		t.Fatalf("exported formula was not sanitized: %q", readRows[0][2])
	}

	// 2. 常规报表：MergeBy + 单隐藏 Sheet 二级级联下拉仅单条范围规则。
	var rBuf bytes.Buffer
	err = ExportReport(&rBuf, ReportOptions{
		SheetName: "Report",
		Columns:   cols[:3],
		MergeBy:   []string{"dept"},
		Rows: []map[string]any{
			{"dept": "研发", "city": "北京", "name": "A"},
			{"dept": "研发", "city": "上海", "name": "B"},
			{"dept": "", "city": "深圳", "name": "C"},
		},
		Cascades: []CascadeDropdown{{
			ParentColIndex: 1,
			ChildColIndex:  2,
			LastRow:        50,
			Options: map[string][]string{
				"研发": {"北京", "上海"},
				"销售": {"广州"},
			},
		}},
	})
	if err != nil {
		t.Fatalf("ExportReport failed: %v", err)
	}
	f, err := excelize.OpenReader(bytes.NewReader(rBuf.Bytes()))
	if err != nil {
		t.Fatalf("open report: %v", err)
	}
	defer func() { _ = f.Close() }()
	dvs, err := f.GetDataValidations("Report")
	if err != nil || len(dvs) != 2 {
		t.Fatalf("expected exactly 2 range DataValidations (parent + child), got %d err=%v", len(dvs), err)
	}

	// 3. 简单模板填充 + 拦截 .. 路径穿越。
	tpl := excelize.NewFile()
	_ = tpl.SetCellValue("Sheet1", "A1", "标题:{{title}}")
	_ = tpl.SetCellValue("Sheet1", "A2", "{{.name}}")
	var tplBytes bytes.Buffer
	_ = tpl.Write(&tplBytes)
	_ = tpl.Close()

	memFS := fstest.MapFS{"tpl.xlsx": &fstest.MapFile{Data: tplBytes.Bytes()}}
	var outTpl bytes.Buffer
	if err := FillTemplate(&outTpl, memFS, "../etc/passwd", nil, nil); err == nil {
		t.Fatalf("expected path traversal blocked in FillTemplate")
	}
	if err := FillTemplate(&outTpl, memFS, "tpl.xlsx", map[string]any{"title": "周报"}, []map[string]any{{"name": "=EVIL"}}); err != nil {
		t.Fatalf("FillTemplate failed: %v", err)
	}
	outF, _ := excelize.OpenReader(bytes.NewReader(outTpl.Bytes()))
	defer func() { _ = outF.Close() }()
	v1, _ := outF.GetCellValue("Sheet1", "A1")
	v2, _ := outF.GetCellValue("Sheet1", "A2")
	if v1 != "标题:周报" || v2 != "'=EVIL" {
		t.Fatalf("unexpected template values: v1=%q v2=%q", v1, v2)
	}

	// 4. ZIP 分片导出。
	var zBuf bytes.Buffer
	err = ExportZipShards(&zBuf, []struct {
		EntryName string
		WriteFn   func(ew io.Writer) error
	}{
		{EntryName: "part1", WriteFn: func(ew io.Writer) error { _, e := ew.Write([]byte("x")); return e }},
	})
	if err != nil {
		t.Fatalf("ExportZipShards: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(zBuf.Bytes()), int64(zBuf.Len()))
	if err != nil || len(zr.File) != 1 {
		t.Fatalf("invalid zip output: err=%v", err)
	}
}
