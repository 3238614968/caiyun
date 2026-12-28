# 相册自动备份与实时转写链路静态追踪（2026-12-28）

## 范围与证据等级

本次仅分析用户已有的 App 静态源码和当前 Go 实现，并运行合成传输测试。不读取实际账号配置、凭据模板或抓包结果，不执行参考脚本，不连接设备、启用麦克风、访问相册或请求真实业务服务。

来源主要是 **13.2.5 的反编译源码**。13.4.3 材料只有有限的任务接口增量，不是新版全量业务实现。以下分清「源码可见」「本地回归已验证」与「新版活动因果关系未确认」；源码中的空方法不能当作真实 App 没有功能，也不能补成猜测的实现。

**控制方式不变：默认所有账号执行已接入动作，只使用管理员端现有任务控制。不增加账号级执行开关。** 真实设备观测、合法授权和附件数据是业务输入，不是新的启用条件配置。

## 一、能确认哪些信息

### 1. 相册自动备份不是单个 HTTP 开关

需要区分四种不同事实：

| 层次 | 能证明什么 | 不能证明什么 |
| --- | --- | --- |
| 营销号码库 `getStatus` | 该号码的匹配结果及营销侧记录 | 当前手机的本地开关、备份服务运行、年度任务完成 |
| 状态同步 `synStatus` | 客户端提交了一个开关值，平台是否受理 | 手机真的改了开关或上传了照片 |
| 本地配置与备份动作 | App 保存设备开关、实际发现/上传文件 | 新版活动一定计数 |
| 活动任务表 `finish` | 对应账号、市场、运行时任务的服务器完成位 | 不能由前面任一接口成功自行推定 |

旧版 `client.utils.ImageBackupAutoOpenUtil` 的可见逻辑如下：

1. `inquireAccountIsInDataBase` 构造 `encodeType="2"` 和编码后的当前账号手机号，调用 `getStatus`，不是提交空对象。
2. `judgeAndHandle` 检查安装/版本标记与本地开关；查询成功要求 `resultCode="200"`、记录存在、`exist=true`，且 `status` 为空或为 1，之后调用状态上报并执行成功回调。该分支使用的是恢复/匹配记录，不是读取手机实时状态。
3. `reportAutoBackupOpenOrClose` 把实际布尔值转为 `status=1|0`，编码当前账号后调用 `synStatus`。
4. 真正的本地赋值在 `ConfigUtil.setImageAutoBackup`：按账号保存本地布尔值；开启时记录当前启用时间。另一个可见 UI 入口 `BackupImageVideoMainActivity3.toAutoBackup` 先设置该值，再启动备份界面。不能据此补出缺失回调到该入口的完整调用关系。

旧接口合同：

| 相对 `openapi` 的路径 | 接口版本 | 可见请求字段 | 证据边界 |
| --- | --- | --- | --- |
| `albumAutoBackup/getStatus` | V1.1 | `encodeType`、`encodeData` | 编码字段的实际赋值可见 |
| `albumAutoBackup/synStatus` | V1.1 | `encodeType`、`encodeData`、`status` | 真实布尔状态转 0/1 可见；受理不等于设备开启 |
| `albumAutoBackup/getSnyRecord` | V1.0 | `encodeType`、`encodeData`、`phoneModel` | 仅接口和请求模型；调用处实际赋值未闭合 |
| `albumAutoBackup/snyRecord` | V1.0 | 前述字段加 `backupConfigTag`、`backupTimestamp` | 标签编码、时间含义和调用时机尚未确认 |

拼写确实是 **`snyRecord` / `getSnyRecord`**，不是 `synRecord`。读取记录返回的 `backupConfigTag`、`backupTimestamp` 也只是字段定义，不能反推构造规则。尤其不能把当前时间或随意的标签写入后宣称完成自动备份。

现有 Go `getStatus` 原先发送空对象，本次已改为必传当前账号，使用已有的手机号编码实现发送两个已证实字段；缺少账号会在发请求前失败。任务提示同步改成「营销记录查询成功，不能证明设备已开启自动备份」。未调用自动置 1、未接入猜测的记录写入、未改变年度任务的真实照片/ZIP快照与完成位复查规则，也未改动旧平台头的整体实现。

### 2. 实时转写已经找到音频会话，不是只差一个笔记 POST

旧版真正的转写传输入口是 WebSocket 升级：

`wss://voice-njs.yun.139.com/vtAdapter/voiceTransfer/multiV2`

这是源码中的地址，不是本次连接过的服务。

| 阶段 | 已确认内容 | 不能替代的真实输入/回执 |
| --- | --- | --- |
| 建立会话 | `NewRecordNoteService.createRequestHeaders` 构造授权、客户端 `sid`、`noteId`、`notebookId`、编码后的标题/笔记本名、录音时间和设备/通道头 | 授权来自合法 SDK 上下文，不能拿活动 JWT 直接替代；笔记及笔记本标识须属于当前账号 |
| 会话参数 | `sessionParam` 声明 `format="pcm"`，并使用 App 运行时策略参数 | 不能仅凭 pcm 推定采样率、位宽、声道或合格时长 |
| 发送音频 | 二进制帧为四字节小端 JSON 字节长度、UTF-8 JSON、实际 PCM 数据；JSON 含字符串 `endFlag`、递增 `index`、当前毫秒 `timestamp` | 序号/时间来自真实会话，音频必须是真实数据，不是空内容或假大小 |
| 结束/回执 | 永久停止发送零音频长度结束帧，`endFlag="1"`，并使用 4601 关闭；接收端识别服务端 `endFlag=true` 后停止识别 | 客户端停止并不等于已获得完整服务端结果，更不等于活动完成 |
| 会话绑定 | 服务端结果的 `sid` 保存为该笔记的转写 `taskId` | 不能把客户端 UUID 与服务端回传标识混为一谈 |
| 附件上传 | `createFile → 分片 PUT → completeUploadFile`；返回 `fileId` 绑定附件 `rsid`，`parentFileId` 绑定附件目录 | 必须上传实际附件，保存真实时长、大小及所有者信息 |
| 保存笔记 | 同步器按笔记类型和转码缓存选择创建路径；`createAudioNote` 的构造从缓存/本地关联取得转码类型、tags、contents、attachments | 缺附件 `rsid` 会拒绝构造；保存请求不是启动实时转写 |

`SyncNoteListTask` 明确区分：`noteType=1` 且存在转码缓存时选择 `CreateAudioNoteTask`，否则可能创建普通笔记；类型 3、4 分别选择另外的创建任务。因此「调用 createAudioNote 成功」既不能证明建立过实时音频会话，也不能不看笔记类型便套用到所有实时录音流程。

## 二、仍拿不到什么，为什么

### 相册链路的断点

`AutoBackupBaseLogic` 的 `getServerBackupModeConfig`、`updateServerBackupConfig` 及两个记录接口回调，在提供的 Java 材料中都是空方法。`BackupImageVideoMainActivity3.backupImage`、部分 UI/权限回调也为空。

因此本轮没有取得以下可执行合同：

- `backupConfigTag` 的真实生成规则、`backupTimestamp` 的单位/来源，以及设备型号如何参与记录匹配。
- 本地开关变化、目录选择、后台备份启动与这两个记录接口的完整顺序。
- 13.4.3 年度任务究竟按开关记录、实际备份、统计事件还是服务端其他规则计数，以及和运行时任务的映射。

本次不能把 `synStatus(1)` 当成突破口；纯 HTTP 请求本身也不能修改 Android 的本地配置。这不代表独立客户端不能完成真实备份，而是不能混淆它与「开启手机相册自动备份」。

### 转写链路的断点

旧版已定位传输、字段真源及保存分流，但 `NewRecordNotePresenter.saveNote`、`syncChangedNote` 等关键保存调度仍为空方法。当前未闭合录音结束时的笔记类型、转码缓存和最终保存组合，也没有新版录音业务回执到 13.4.3 活动完成位的确定映射。

13.4.3 的现有增量接口只直接证明任务 list/register/complete 的合同，不能据此发明录音完成事件；普通 FunAI 的 `transcriptioncompleted` 也不能挪用。增量没有命中某名称不等于新版没有该接口。

本次没有提取授权、搜索新密钥、绕过传输保护或补造业务状态。找到了旧版 WS 协议，不等于已经提供了可对所有账号自动完成的新版转写执行器。

## 三、怎么使用本轮结果

### 已落地的修正

- 营销记录查询携带编码后的当前账号，拒绝空账号；没有新增配置项。
- 日志明确区分营销记录、设备开关和活动完成，不因记录为 1 自动上报或完成任务。
- 合成测试覆盖双账号的编码身份、请求只含两个查询字段、缺账号零请求、不同记录状态均不触发状态写入，以及旧信封兼容性。
- 真实照片/快照、视频等之前接入的动作及管理员统一控制继续保留，不为了缺证据的两条链路停用其他任务。

### 要闭合新版完成判定，最小需要的业务证据

以下是后续验证设计，不是本轮已经执行的操作；设备/账号上的动作需另行明确授权。

| 链路 | 最小需要补齐的证据 | 成功判据 |
| --- | --- | --- |
| 相册自动备份 | 新版非桩业务实现，或在持有人自有账号/设备上一次真实开启的脱敏业务顺序：开启前状态、真实开关变化、记录字段来源、实际备份回执和同一任务复查 | 同一账号、同一市场、同一运行时任务的完成位真实改变；仅返回 200 不够 |
| 实时转写 | 新版非桩保存调度，或一次自有短语音的脱敏会话摘要：会话/笔记/附件关联、真实时长与大小、结束回执、实际保存类型和任务复查 | 确认服务端接收了真实音频、附件和笔记保存成功，再确认对应完成位改变 |

不需要提交完整相册、整个笔记数据库、完整 HAR、Cookie、Token、授权或原始录音内容。可只保留操作顺序、字段名、脱敏后稳定的关联代号、必要业务码及完成位前后值。不要用随机标识替换跨步骤关联后再据此判断因果。

证据补齐后才能选择准确的 Go 会话/保存路径；仍须使用当前账号合法授权、真实媒体、执行上限、取消和未知写入不重提，并以新任务完成位判定结果。不增加账号开关，也不因缺少设备证据发送假状态。

## 源码定位索引

以下为逻辑类名及本地反编译材料行号，不包含私人工作站路径或账号信息。

| 来源（13.2.5，除特别注明） | 位置与用途 |
| --- | --- |
| `com.chinamobile.mcloud.client.utils.ImageBackupAutoOpenUtil` | 39–54 查询身份构造；60–86 状态上报；89–136 恢复条件和回调 |
| `com.chinamobile.mcloud.client.utils.ConfigUtil` | 1487–1495 本地开关及启用时间 |
| `com.mcloud.backup.ui.image.BackupImageVideoMainActivity3` | 515–538 备份桩、真实本地赋值入口及 UI 桩 |
| `com.chinamobile.mcloud.mcsapi.caixun.ICaixunApi` | 232–234、267–269、473–475、484–486 四条接口与版本 |
| `caixun.backupconfig.GetSnyRecordReq / SnyRecordReq / GetSnyRecordResp` | 请求字段及记录响应；不包含字段赋值合同 |
| `com.mcloud.backup.autosync.AutoBackupBaseLogic` | 151–176 回调桩；295–297、409–411 查询/更新桩 |
| `com.chinamobile.caiyun.note.sdk.core.ApiConfiguration` | 42，WS 地址 |
| `note.sdk.service.new_record_note.NewRecordNoteService` | 797–879 发送与关闭；896–964 会话头；2266–2317 服务端 sid 与结束回执 |
| `note.sdk.ws.MIGUUtil` | 43–57 二进制帧格式 |
| `note.sdk.api.note.request.CreateAudioNoteReq` | 31–82 转码缓存、笔记本/内容/附件真源及未上传附件检查 |
| `note.sdk.service.sync.SyncNoteListTask` | 262–273 保存任务分流 |
| `note.sdk.service.sync.UploadAttachmentTask` | 179–218、487–500、518–540 实际附件上传及标识绑定 |
| `note.sdk.ui.new_record_note.NewRecordNotePresenter` | 1307–1358 实际时长/大小；1867–1917 保存调度桩 |
| 13.4.3 增量 `INewUserApi` | 14–33 新任务接口；不能证明音频或备份业务的完成事件 |

## 本轮验证记录

本次查询修正后的实际验证结果：

- Go 1.27.5、CGO=0、离线依赖：新增聚焦回归重复 2 次、CPU=1/4、随机顺序通过；全量 `go test ./...`、`go vet ./...`、`go build ./...`、`go mod tidy -diff`、`go mod verify` 通过。
- Go 1.26.12：查询修正、新活动/API、邀请及管理员统一控制聚焦回归重复 2 次、CPU=1/4、随机顺序通过。
- Go 格式、差异空白和八份本轮代码/文档的 UTF-8、LF、末尾换行检查通过。

本轮未连接真实服务或设备；未把静态发现写成线上完成结论。未执行 race/CGO、真实数据库或容器验证，也不借用此前发布 CI 作为本轮证明。提交前另行通过前端类型检查、Lint、112项单测、构建及体积预算。
