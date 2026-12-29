package excel

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/xuri/excelize/v2"
)

// StreamExportOptions 定义大数据流式导出参数（不做 MergeBy 合并）。
type StreamExportOptions struct {
	SheetName     string
	Columns       []Column
	IncludeFields []string
	ExcludeFields []string
	Dict          *DictCache
	MaxRows       int
	FetchPage     func(page int) ([]map[string]any, error)
}

// StreamExport 使用 excelize.StreamWriter 分页流式写出大表并执行公式防护。
func StreamExport(w io.Writer, opts StreamExportOptions) (int, error) {
	if w == nil || opts.FetchPage == nil {
		return 0, errors.New("excel: writer and FetchPage are required")
	}
	cols := FilterColumns(opts.Columns, opts.IncludeFields, opts.ExcludeFields)
	if len(cols) == 0 {
		return 0, errors.New("excel: no columns to export")
	}
	sheet := SanitizeSheetName(opts.SheetName)

	f := excelize.NewFile()
	defer func() { _ = f.Close() }()
	defaultSheet := f.GetSheetName(0)
	if defaultSheet != sheet {
		if err := f.SetSheetName(defaultSheet, sheet); err != nil {
			return 0, err
		}
	}

	sw, err := f.NewStreamWriter(sheet)
	if err != nil {
		return 0, err
	}

	headers := make([]any, len(cols))
	for i, c := range cols {
		headers[i] = SanitizeExcelFormula(c.Header)
	}
	if err := sw.SetRow("A1", headers); err != nil {
		return 0, err
	}

	rowIdx := 2
	written := 0
	for page := 1; ; page++ {
		rows, err := opts.FetchPage(page)
		if err != nil {
			return written, err
		}
		if len(rows) == 0 {
			break
		}
		for _, rec := range rows {
			if opts.MaxRows > 0 && written >= opts.MaxRows {
				return written, fmt.Errorf("excel: export exceeded max rows %d", opts.MaxRows)
			}
			vals := make([]any, len(cols))
			for i, c := range cols {
				v := rec[c.Field]
				if v == nil {
					vals[i] = ""
					continue
				}
				s := fmt.Sprint(v)
				if opts.Dict != nil && c.DictType != "" {
					if lbl, dErr := opts.Dict.ToLabel(c.DictType, s); dErr == nil {
						s = lbl
					}
				}
				vals[i] = SanitizeExcelFormula(s)
			}
			cell, err := excelize.CoordinatesToCellName(1, rowIdx)
			if err != nil {
				return written, err
			}
			if err := sw.SetRow(cell, vals); err != nil {
				return written, err
			}
			rowIdx++
			written++
		}
	}
	if err := sw.Flush(); err != nil {
		return written, err
	}
	if err := f.Write(w); err != nil {
		return written, err
	}
	return written, nil
}

// StreamImportOptions 定义流式导入参数与防 DoS 上限。
type StreamImportOptions struct {
	SheetName     string
	MaxRows       int
	MaxUnzipBytes int64
	HandleRow     func(rowNum int, headers []string, values []string) []RowError
}

// StreamImport 使用 Rows 流式逐行读取 Excel，带解压字节上限与最大行数保护，返回结构化错误列表。
func StreamImport(r io.Reader, opts StreamImportOptions) ([]RowError, error) {
	if r == nil || opts.HandleRow == nil {
		return nil, errors.New("excel: reader and HandleRow are required")
	}
	maxUnzip := opts.MaxUnzipBytes
	if maxUnzip <= 0 {
		maxUnzip = 64 << 20
	}
	maxRows := opts.MaxRows
	if maxRows <= 0 {
		maxRows = DefaultMaxReportRows
	}

	f, err := excelize.OpenReader(r, excelize.Options{UnzipSizeLimit: maxUnzip})
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	sheet := opts.SheetName
	if sheet == "" {
		sheet = f.GetSheetName(0)
	}
	rows, err := f.Rows(sheet)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var headers []string
	var errs []RowError
	rowNum := 0
	for rows.Next() {
		rowNum++
		if rowNum == 1 {
			headers, err = rows.Columns()
			if err != nil {
				return errs, err
			}
			for i := range headers {
				headers[i] = strings.TrimSpace(headers[i])
			}
			continue
		}
		if rowNum-1 > maxRows {
			return errs, fmt.Errorf("excel: import exceeded max rows %d", maxRows)
		}
		vals, err := rows.Columns()
		if err != nil {
			return errs, err
		}
		if rowErrs := opts.HandleRow(rowNum, headers, vals); len(rowErrs) > 0 {
			errs = append(errs, rowErrs...)
		}
	}
	return errs, rows.Error()
}
