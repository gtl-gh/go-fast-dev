// Package file 提供流式分片上传编排、本地存储驱动与 4 项高 ROI 文件安全防线。
//
// 4 项高 ROI 安全防线（拒绝过度防御）：
//  1. UUIDv7 + 白名单小写后缀重命名，展示名 NFKC 规范化并拒绝双换行符/BiDi/Windows 保留名；
//  2. 大小硬上限 + 前 4KB 魔数校验（含 OOXML [Content_Types].xml 结构校验）；
//  3. 压缩包/OOXML 有界 ZipBomb 与 ZipSlip 检测（Central Directory、共享解压预算、禁 symlink）；
//  4. 下载/预览安全响应头（nosniff + sandbox CSP + 禁内联 html/svg + RFC 5987 文件名）。
//
// 并发安全：LocalStore 与 ChunkUploadOrchestrator 并发安全（合并流转基于 DB CAS）。
package file
