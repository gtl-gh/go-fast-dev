package excel

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"regexp"
	"strings"

	"github.com/xuri/excelize/v2"
)

var definedNameRe = regexp.MustCompile(`^[A-Za-z_\p{Han}][A-Za-z0-9_.\p{Han}]{0,60}$`)

// CascadeDropdown 描述基于单隐藏 Sheet _dict_options 的二级级联下拉规则。
type CascadeDropdown struct {
	ParentColIndex int                 // 1-based Excel 列号
	ChildColIndex  int                 // 1-based Excel 列号
	LastRow        int                 // 主表应用下拉的最后一行
	Options        map[string][]string // 一级值 -> 二级选项列表
}

// ReportOptions 定义常规报表模式导出参数（受 MaxRows 硬上限保护）。
type ReportOptions struct {
	SheetName string
	Columns   []Column
	Rows      []map[string]any
	MergeBy   []string // 按指定字段连续相同合并（空值中断）
	MaxRows   int
	Cascades  []CascadeDropdown
}

// ExportReport 生成支持 MergeBy 合并、必填表头高亮/批注与单条范围规则二级级联下拉的报表 Excel。
func ExportReport(w io.Writer, opts ReportOptions) error {
	maxRows := opts.MaxRows
	if maxRows <= 0 {
		maxRows = DefaultMaxReportRows
	}
	if len(opts.Rows) > maxRows {
		return fmt.Errorf("excel: report rows %d exceed limit %d", len(opts.Rows), maxRows)
	}
	if len(opts.Columns) == 0 {
		return errors.New("excel: columns cannot be empty")
	}
	sheet := SanitizeSheetName(opts.SheetName)

	f := excelize.NewFile()
	defer func() { _ = f.Close() }()
	def := f.GetSheetName(0)
	if def != sheet {
		if err := f.SetSheetName(def, sheet); err != nil {
			return err
		}
	}

	reqStyle, _ := f.NewStyle(&excelize.Style{
		Font: &excelize.Font{Bold: true, Color: "#B91C1C"},
		Fill: excelize.Fill{Type: "pattern", Color: []string{"#FEE2E2"}, Pattern: 1},
	})
	for i, c := range opts.Columns {
		cell, _ := excelize.CoordinatesToCellName(i+1, 1)
		_ = f.SetCellValue(sheet, cell, SanitizeExcelFormula(c.Header))
		if c.Required {
			_ = f.SetCellStyle(sheet, cell, cell, reqStyle)
		}
		if c.Comment != "" {
			_ = f.AddComment(sheet, excelize.Comment{Cell: cell, Author: "system", Text: c.Comment})
		}
		if c.Width > 0 {
			colName, _ := excelize.ColumnNumberToName(i + 1)
			_ = f.SetColWidth(sheet, colName, colName, c.Width)
		}
	}

	for rIdx, rec := range opts.Rows {
		excelRow := rIdx + 2
		for cIdx, c := range opts.Columns {
			cell, _ := excelize.CoordinatesToCellName(cIdx+1, excelRow)
			if v := rec[c.Field]; v != nil {
				_ = f.SetCellValue(sheet, cell, SanitizeExcelFormula(fmt.Sprint(v)))
			}
		}
	}

	if err := applyMergeBy(f, sheet, opts.Columns, opts.Rows, opts.MergeBy); err != nil {
		return err
	}
	if len(opts.Cascades) > 0 {
		if err := applyCascadeDropdowns(f, sheet, opts.Cascades); err != nil {
			return err
		}
	}
	return f.Write(w)
}

func applyMergeBy(f *excelize.File, sheet string, cols []Column, rows []map[string]any, mergeBy []string) error {
	if len(mergeBy) == 0 || len(rows) < 2 {
		return nil
	}
	mergeSet := toSet(mergeBy)
	for cIdx, c := range cols {
		if _, ok := mergeSet[c.Field]; !ok {
			continue
		}
		start := 0
		for i := 1; i <= len(rows); i++ {
			curVal := ""
			prevVal := fmt.Sprint(rows[start][c.Field])
			if rows[start][c.Field] == nil {
				prevVal = ""
			}
			if i < len(rows) && rows[i][c.Field] != nil {
				curVal = fmt.Sprint(rows[i][c.Field])
			}
			// 空值强制中断合并，防止把不相关行误合并为一块。
			if i == len(rows) || prevVal == "" || curVal != prevVal {
				if prevVal != "" && i-start > 1 {
					top, _ := excelize.CoordinatesToCellName(cIdx+1, start+2)
					bot, _ := excelize.CoordinatesToCellName(cIdx+1, i+1)
					if err := f.MergeCell(sheet, top, bot); err != nil {
						return err
					}
				}
				start = i
			}
		}
	}
	return nil
}

// applyCascadeDropdowns 将全部级联选项写入单个隐藏 Sheet _dict_options，
// 并仅为主表父/子列各写入单条范围 DataValidation 规则（杜绝 N×1000 条规则膨胀）。
func applyCascadeDropdowns(f *excelize.File, sheet string, cascades []CascadeDropdown) error {
	const dictSheet = "_dict_options"
	if _, err := f.NewSheet(dictSheet); err != nil {
		return err
	}
	if err := f.SetSheetVisible(dictSheet, false); err != nil {
		return err
	}

	nextCol := 1
	for _, cd := range cascades {
		if cd.LastRow < 2 || len(cd.Options) == 0 {
			continue
		}
		parentListCol := nextCol
		nextCol++
		pRow := 1
		for parent, children := range cd.Options {
			if !definedNameRe.MatchString(parent) {
				return fmt.Errorf("excel: invalid cascade parent name %q", parent)
			}
			pCell, _ := excelize.CoordinatesToCellName(parentListCol, pRow)
			_ = f.SetCellValue(dictSheet, pCell, parent)
			pRow++

			if len(children) == 0 {
				continue
			}
			childCol := nextCol
			nextCol++
			colName, _ := excelize.ColumnNumberToName(childCol)
			for i, ch := range children {
				cCell, _ := excelize.CoordinatesToCellName(childCol, i+1)
				_ = f.SetCellValue(dictSheet, cCell, ch)
			}
			ref := fmt.Sprintf("%s!$%s$1:$%s$%d", dictSheet, colName, colName, len(children))
			if err := f.SetDefinedName(&excelize.DefinedName{Name: parent, RefersTo: ref}); err != nil {
				return err
			}
		}

		// 父列单条范围验证规则。
		pColName, _ := excelize.ColumnNumberToName(cd.ParentColIndex)
		dColName, _ := excelize.ColumnNumberToName(parentListCol)
		pFormula := fmt.Sprintf("%s!$%s$1:$%s$%d", dictSheet, dColName, dColName, pRow-1)
		dvParent := excelize.NewDataValidation(true)
		dvParent.Sqref = fmt.Sprintf("%s2:%s%d", pColName, pColName, cd.LastRow)
		dvParent.SetSqrefDropList(pFormula)
		if err := f.AddDataValidation(sheet, dvParent); err != nil {
			return err
		}

		// 子列单条范围 INDIRECT 规则（锚定首行引用相对展开）。
		cColName, _ := excelize.ColumnNumberToName(cd.ChildColIndex)
		indirectFormula := fmt.Sprintf("INDIRECT($%s2)", pColName)
		if len(indirectFormula) > 255 {
			return errors.New("excel: dropdown formula exceeds 255 chars")
		}
		dvChild := excelize.NewDataValidation(true)
		dvChild.Sqref = fmt.Sprintf("%s2:%s%d", cColName, cColName, cd.LastRow)
		dvChild.SetSqrefDropList(indirectFormula)
		if err := f.AddDataValidation(sheet, dvChild); err != nil {
			return err
		}
	}
	return nil
}

// FillTemplate 基于 fs.FS 安全根目录加载单表模板并填充单对象标量（{{key}}）与单列表（{{.field}} 起始行纵向扩展）。
// 严禁路径穿越（.. 或绝对路径），所有填充值均执行 SanitizeExcelFormula。
func FillTemplate(w io.Writer, fsys fs.FS, templatePath string, scalars map[string]any, rows []map[string]any) error {
	if fsys == nil || w == nil {
		return errors.New("excel: fsys and writer are required")
	}
	norm := strings.ReplaceAll(templatePath, "\\", "/")
	if norm == "" || strings.HasPrefix(norm, "/") || strings.Contains(norm, "..") || !fs.ValidPath(path.Clean(norm)) {
		return errors.New("excel: invalid template path")
	}
	fp, err := fsys.Open(path.Clean(norm))
	if err != nil {
		return err
	}
	defer func() { _ = fp.Close() }()

	f, err := excelize.OpenReader(fp)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	sheet := f.GetSheetName(0)
	grid, err := f.GetRows(sheet)
	if err != nil {
		return err
	}

	listRow := -1
	listCols := make(map[int]string)
	for rIdx, row := range grid {
		for cIdx, cellVal := range row {
			if strings.HasPrefix(cellVal, "{{.") && strings.HasSuffix(cellVal, "}}") {
				listRow = rIdx + 1
				listCols[cIdx+1] = strings.TrimSuffix(strings.TrimPrefix(cellVal, "{{."), "}}")
				continue
			}
			updated := cellVal
			for k, v := range scalars {
				token := "{{" + k + "}}"
				if strings.Contains(updated, token) {
					updated = strings.ReplaceAll(updated, token, SanitizeExcelFormula(fmt.Sprint(v)))
				}
			}
			if updated != cellVal {
				cell, _ := excelize.CoordinatesToCellName(cIdx+1, rIdx+1)
				_ = f.SetCellValue(sheet, cell, updated)
			}
		}
	}

	if listRow > 0 && len(listCols) > 0 {
		for i, rec := range rows {
			targetRow := listRow + i
			for colIdx, field := range listCols {
				cell, _ := excelize.CoordinatesToCellName(colIdx, targetRow)
				val := ""
				if v := rec[field]; v != nil {
					val = SanitizeExcelFormula(fmt.Sprint(v))
				}
				_ = f.SetCellValue(sheet, cell, val)
			}
		}
	}
	return f.Write(w)
}

// ExportZipShards 将多个分片 Excel 流式打包为单个 ZIP 文件，并清洗 ZipEntry 名称防路径穿越。
func ExportZipShards(w io.Writer, shards []struct {
	EntryName string
	WriteFn   func(ew io.Writer) error
}) error {
	zw := zip.NewWriter(w)
	defer func() { _ = zw.Close() }()

	for i, s := range shards {
		name := SanitizeSheetName(strings.TrimSuffix(s.EntryName, ".xlsx")) + ".xlsx"
		if name == ".xlsx" {
			name = fmt.Sprintf("part_%d.xlsx", i+1)
		}
		fw, err := zw.Create(name)
		if err != nil {
			return err
		}
		if err := s.WriteFn(fw); err != nil {
			return err
		}
	}
	return zw.Close()
}
