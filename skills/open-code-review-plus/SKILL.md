---
name: open-code-review-plus
description: >
  使用二次开发增强版 open-code-review (`ocr`) CLI 执行 AI 代码审查、全仓扫描与离线 HTML 报告生成。
  本 skill 作为原版 open-code-review 的完整增强替代版，覆盖工作区/单次提交/分支差异审查 (`ocr review`)、
  全仓/目录扫描 (`ocr scan`)、自定义规则 (`--rule`)、团队只读知识库按需检索 (`--knowledge-dir`)、
  背景文档 (`--background-file`) 以及单仓/多仓联合离线 HTML 报告生成 (`--report` + `ocr report`)。
license: Apache-2.0
metadata:
  author: open-code-review-contributors
  version: "1.0.0"
---

# Open Code Review Plus

本 skill 用于指导 AI 代理调用增强版 `ocr` CLI 完成代码审查与报告交付，涵盖基础 diff 审查、全仓扫描、团队知识库按需检索以及结构化离线 HTML 报告生成。

---

## 工作流

### 第 1 步：整理业务背景与知识库输入

1. **业务背景（推荐）**：分析待审查的提交、分支或改动，提炼简明业务背景，通过 `--background`（行内文本）或 `--background-file`（Markdown 文件，优先级高于 `--background`）传入。
   - `--background-file` 建议控制在 **2000 字符以内**（超过 2000 会告警，超过 8000 会中止）。
   - 长篇项目规范与框架文档不要塞进背景文件，应放入知识库目录，并在背景文件里简明引导模型按需查阅。
2. **只读知识库（`--knowledge-dir`，二次开发核心能力）**：
   - 当项目有内部框架文档、开发规范、自定义审查规则时，通过 `--knowledge-dir <知识库目录绝对路径>` 挂载（只读参考，不计入待审代码）。
   - 多技术栈项目（如前端与后端）应分别挂载各自独立的知识库目录，避免无关文档干扰检索。

### 第 2 步：执行审查或全量扫描

直接调用 `ocr` 执行审查（默认环境已具备增强版 `ocr` CLI）。需要 AI 读取精简结果时使用 `--audience agent`；人工终端实时查看进度使用默认 `human`。

```bash
# 基本 diff 审查（AI 代理调用推荐加 --audience agent）
ocr review --audience agent --background "本次变更业务背景" [参数...]

# 挂载背景文件 + 知识库，并输出结构化报告材料 JSON
ocr review \
  --repo <仓库路径> \
  --from <基线分支> --to <目标分支> \
  --background-file <背景文档路径> \
  --knowledge-dir <知识库目录路径> \
  --report <输出路径.json>
```

**常用入口速查：**

| 用户意图 | 执行命令 |
| --- | --- |
| 审查当前工作区改动（暂存 + 未暂存 + 未跟踪） | `ocr review --audience agent -b "业务背景"` |
| 审查分支差异 / PR（merge-base 三点 diff） | `ocr review --audience agent -b "业务背景" --from <base> --to <head>` |
| 审查单次 commit / tag | `ocr review --audience agent -b "业务背景" --commit <hash>` |
| 预览待审文件清单（不调大模型，快速确认范围） | `ocr review --preview [--from <base> --to <head>]` |
| 全仓或指定目录/文件扫描（不依赖 git diff） | `ocr scan --repo <仓库路径> [--path <目录或文件,逗号分隔>]` |
| 断点续跑失败或超时的范围/提交审查 | `ocr review --from <base> --to <head> --resume <session-id>` |
| 保存报告材料 JSON 供后续生成 HTML | 在 `ocr review` 末尾追加 `--report <输出路径.json>` |

**常用参数说明：**
- `--repo <path>`：指定 Git 仓库根目录（默认当前目录）。
- `--output <path>` / `-o`：将审查文本/JSON 结果写入 UTF-8 文件，避免长输出被终端截断。
- `--concurrency <n>`：并发分组数（默认 8；若遇服务商 HTTP 503 或限流，调低至 `4` 或 `2`）。
- `--timeout <分钟>`：每轮任务超时预算（默认 15 分钟；`--effort low|medium|high` 分别对应不同轮数）。
- `--exclude '<patterns>'`：逗号分隔的 gitignore 风格排除模式，与 `rule.json` 排除项合并。

### 第 3 步：生成离线 HTML 报告（二次开发核心能力）

基于 `ocr review --report` 产出的报告材料 JSON，使用 `ocr report` 生成单文件、零依赖、可离线浏览器打开的中文 HTML 报告：

```bash
# 单仓离线 HTML 报告
ocr report \
  --input <项目材料.json> \
  --output <输出报告.html>

# 多仓联合离线 HTML 报告（如前后端分支审查合并汇报）
ocr report \
  --input <前端材料.json> \
  --input <后端材料.json> \
  --output <联合报告.html>
```

**关键行为说明：**
- **防误覆盖**：若 `--output` 目标文件已存在，命令会直接报错退出，防止覆盖已有成果；重跑或演示时请使用新文件名或临时目录。
- **大材料自动混合渲染**：当合并问题数 > 100 或总输入体积 > 256 KB 时，自动切换为「AI 生成执行摘要与核心风险研判 + 程序确定性渲染全量交互式明细」，避免爆上下文，支持离线按项目/严重等级/类别/提交人筛选、搜索与分页。
- 建议输出文件采用简洁的 `项目_日期_分支` 命名，例如 `jk_20261209_dev1129-1206.json`、`jk-all_20261209_dev1129-1206.html`。

### 第 4 步：汇总反馈与按需修复

1. **结果汇总**：每条审查评论包含 `path`、`content`、`start_line`/`end_line`、`category`（bug / security / performance / maintainability / test / style / documentation / other）、`severity`（critical / high / medium / low）及可选 `suggestion_code`/`existing_code`。
   - 向用户呈现时按严重等级分组，过滤明显误报或琐碎的 `low` 级别噪音。
   - **定位失败兜底**：当 `start_line` 和 `end_line` 均为 `0` 时，读取评论内容并查阅目标文件对应代码段自行定位，再给出建议或修复。
2. **修复确认**：
   - 仅当用户明确提出“审查并修复”时，才直接修改代码（优先处理 critical / high / medium，复杂改动说明方案）；
   - 若用户只要求“审查”或“生成报告”，不得擅自修改业务代码；
   - 修复完成后提交前请用户确认。

---

## 自定义语言规则（`--rule` / `rule.json`）

除 `--knowledge-dir` 外，`ocr` 还支持按文件路径 glob 配置语言级规则，优先级从高到低：
1. `--rule <path>`
2. `<repo>/.opencodereview/rule.json`
3. `~/.opencodereview/rule.json`
4. 系统内置默认规则

默认首个命中规则替换系统规则；如需与系统规则合并，设置 `"merge_system_rule": true`：

```json
{
  "rules": [
    {
      "path": "**/*.java",
      "rule": "All new methods must validate required parameters for null",
      "merge_system_rule": true
    }
  ]
}
```

可通过 `ocr rules check <文件路径>` 预览某文件命中的规则来源。

---

## 进阶选项与模型配置

**输出与模型控制：**
- `--format text|json|sarif`：原生输出格式（`text` 人工阅读、`json` 机器解析、`sarif` 对接代码扫描平台）。
- `--provider <name>` / `--model <name>`：仅本次运行临时覆盖模型供应商或模型名（不修改全局配置）。
- `--max-tokens <n>` / `--max-tokens-budget <n>`：分别控制单组 prompt 上限与整次运行总 token 预算；超预算时安全收敛并输出已完成部分，未完成项标记为 `failed(budget)`。
- `--no-filter`：跳过 LLM 后置过滤，保留全部原始审查评论。

**模型配置与会话回放：**
```bash
# 交互式配置模型供应商（支持主流模型与自定义 OpenAI/Anthropic 协议内网网关）
ocr config provider

# 交互式切换默认模型
ocr config model

# 测试当前模型连通性
ocr llm test

# 浏览器回放历史审查会话详情与工具调用日志
ocr viewer
```

---

## 注意事项（Gotchas）

- **工作区模式含未跟踪文件**：直接运行 `ocr review` 会同时审查暂存、未暂存和未跟踪文件；如需缩小范围请先精准暂存或指定分支/提交。
- **避免截断大输出**：不要把 `ocr review` 输出通过管道接 `head`/`tail`，大审查使用 `--output <path>` 或 `--report <path>` 落盘后完整读取。
- **大仓库先预览**：百级以上文件变更先跑 `--preview` 确认筛选清单，排除构建产物、依赖和超大迁移脚本后再正式审查。
- **评论语言**：由配置项 `language` 控制（可设为 `中文` 或 `English`）。
- **断点续跑限制**：`--resume <session-id>` 仅支持分支范围和单次 commit 审查，不支持工作区模式；失败记录可通过 `ocr session list` 查看。

---

## 常见排错

- **LLM 连接或鉴权失败**：运行 `ocr config provider` 重新配置并用 `ocr llm test` 验证连通性；切勿猜测或硬编码 API Key。
- **频繁出现 `provider error (HTTP 503)`**：表示服务商瞬时限流或过载，末尾带 `-> succeeded` 说明已自动重试成功；若频发请降低 `--concurrency`（如 `--concurrency 4`）。
- **部分文件 `LLM request timed out`（`status = partial`）**：已完成文件的结果已完整保留；如需补全失败项，用 `--resume <run_id>` 配合较小并发仅续跑失败分组。
- **`HTML file ... already exists`**：更换 `--output` 路径或先清理旧 HTML 文件后再执行 `ocr report`。
