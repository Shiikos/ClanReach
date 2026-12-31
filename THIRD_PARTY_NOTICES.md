# 第三方组件

放在 `web/static/vendor/` 里、随程序一起分发的前端库，每个目录里都有它自己的许可证原文：

| 组件 | 版本 | 许可证 |
|---|---|---|
| [Quill](https://github.com/slab/quill) | 2.0.2 | BSD-3-Clause |
| [Marked](https://github.com/markedjs/marked) | 15.0.7 | MIT |
| [DOMPurify](https://github.com/cure53/DOMPurify) | 3.2.4 | MPL-2.0 或 Apache-2.0 |
| [html2canvas](https://github.com/niklasvh/html2canvas) | 1.4.1 | MIT |

去掉了文件末尾指向源码映射（source map）的注释，其他内容没有改动。

Go 依赖见 `go.mod`，许可证都是 MIT、BSD 或 Apache-2.0。
