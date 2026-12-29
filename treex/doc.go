// Package treex 提供零反射的纯泛型多根树构建、叶子提取与路径索引工具。
//
// 核心特性：
//   - BuildMultiRoot 通过 allParentIDs - allNodeIDs 识别断根子树，完美适配 datascope 裁剪场景；
//   - 内置 visited 环检测与 MaxDepth 深度保护，杜绝环数据引发栈溢出；
//   - 空结果统一返回非 nil 空切片。
//
// 并发安全：全部函数为无共享状态纯函数，并发安全。
package treex
