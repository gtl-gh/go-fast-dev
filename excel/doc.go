// Package excel 提供基于 excelize/v2 的双模式 Excel 导入导出（大数据流式模式 + 常规报表模式）、
// 单表 fs.FS 安全模板填充、单隐藏 Sheet 二级级联下拉、公式注入防护、字典缓存与流式 ZIP 导出。
//
// 核心特性：
//   - SanitizeExcelFormula 前置 '\” 防御 Excel 公式注入；
//   - 全局单例 validator.New() 与请求级 DictCache（多值字典拆分全量转换 + 树形字典路径映射）；
//   - 常规报表支持 MergeBy（空值中断）与单隐藏 Sheet _dict_options 单条范围规则 =INDIRECT(...)；
//   - 简单模板填充限定于 fs.FS 安全根目录，拒绝路径穿越；
//   - 结构化行错误返回，严禁拼接 HTML <br/>。
//
// 并发安全：包内无请求级共享可变状态，validator 单例并发安全。
package excel
