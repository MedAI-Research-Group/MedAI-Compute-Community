# 训练指标与逐卡显存（#76）

在「实验档案」找到目标运行，点击「查看曲线」。选择指标、横坐标，点击图例切换训练集和验证集。点击「继续加载样本」读完历史，之后用「增量刷新」查看追加记录。查询时间与最后样本时间之差包括写入缓冲和采样间隔。没有事件时仍可查看档案及显存。

## 最小接入

平台提交和手工登记启动的脚本都能读取 MEDAI_EVENT_DIR。它指向 /data/medai-<run UUID>.events，位于当前工作目录根部，与项目子目录无关。每个批次独立，重启续写沿用本批次目录、全局 step，创建新的事件文件。多进程仅让一个进程写相同指标。以下 PyTorch 示例只写合成数据。

```python
import os
from torch.utils.tensorboard import SummaryWriter

with SummaryWriter(os.environ["MEDAI_EVENT_DIR"]) as writer:
    for step in (1, 2):
        writer.add_scalar("epoch", 1, step)
        writer.add_scalar("train/loss", 0.5 / step, step)
        writer.add_scalar("train/lr", 0.001, step)
        if step == 2:
            writer.add_scalar("val/dice", 0.75, step)
            writer.add_scalar("val/iou", 0.6, step)
            writer.add_scalar("val/accuracy", 0.8, step)
    writer.flush()
```

仅读取目录直接子文件 events.out.tfevents.*，支持 TFRecord 的 simple_value 和零维 float32/float64 TensorProto。标签忽略大小写。训练前后缀 train、training，验证前后缀 val、valid、validation，分隔符可用 /、_、- 或点。缺省为 train。Loss/train、val_dice、validation/IoU 均可用。未知标签、非有限值和缺少有效时间的事件不入曲线。

| 指标 | 标准名 | 其他标签 | 单位 |
| --- | --- | --- | --- |
| 损失 | loss | | 无量纲原值 |
| Dice | dice | dice_score | 0 到 1 比例 |
| IoU | iou | | 0 到 1 比例 |
| Accuracy | accuracy | acc | 0 到 1 比例 |
| 学习率 | lr | learning_rate | 无量纲原值 |
| 轮次 | epoch | | 非负整数 |
| 显存 | gpu | 平台采样，无需写入 | 整张卡占用百分比 |

指标由成员写入，平台不会自动转换百分数、统一损失函数或校准时钟。轮次取同一步同划分的 epoch，验证集缺省时可复用同一步训练 epoch。没有对应记录的点不显示在轮次轴。不要用上次值、零或最近时间补齐缺样。

## 查询与复用

GET /instance/training?series=<run UUID>，后续请求附加 cursor。使用现有成员鉴权、响应信封与 no-store。每次核对当前账号和运行归属，读取文件另经 OpenWorkDirectory 复核权限。工作目录清理后无法还原历史标量，显存与档案仍按各自保留周期查询。服务端入口为 service/instance.TrainingSeries(ctx, owner, run, cursor)。

- data.run 对应档案 run。checkedAt、time 均为 Unix 毫秒。points 为本页 TensorBoard 增量，元素示例为 {"metric":"dice","split":"val","step":2,"time":1700000000500,"value":0.75}。epoch 同样作为点传输。
- cursor 为不透明的本次读取位置，按运行单独保存。more 为真时继续请求，直至读完。reset 为真时先清空旧点，鉴权或请求失败也应清空。服务端使用 service/series.Merge(previous, page.Points)，前端使用 series.mjs 的 mergeSeries(previous, page)、coordinates(rows, metric, split, axis)。按划分、指标与步数去重，取时间较新者，同毫秒取后读者，按步数排序。迟到小步数仍会更新。文件替换、明显截短或文件顺序改变会重读。假设文件只追加，同 inode 等长原地改写需收起后重新打开。
- gpu 为每次完整替换的逐卡数组，按启动设备顺序编号，空列可能为 null。每点含 time 和 value，空值表示探针缺样。按账号、实例、节点、分配区间、容器启动代次和运行时间窗筛选。gapMs 为断线阈值，沿用用量统计的 55 秒。显存独立使用时间轴，不按训练步数插值。
- warnings 为可展示提示。最多 64 个事件文件，单条记录上限 8 MiB、4096 个标量。分页在完整记录边界进行。校验失败或末条不完整时保留之前的数据，下次从该条继续。显存快照最多 50000 条，超出会提示。没有新增点时仍须检查 warnings 和 reset。
- #77 按运行独立读取并关联档案元数据。#78 应在服务端从空游标读完，按 run、split、metric 和 step 匹配，按时间处理同分先达。不要信任客户端游标、未读完的页或损坏文件来判定最终最佳。事件不证明检查点存在，须独立核实文件、权限、版本与校验值。

## 最佳模型保存（#78）

在「实验档案 → 查看曲线」选训练指标，再选择划分、方向和来源（1–48 个英文字母、数字、连字符或下划线）。点击「校验并保存最佳模型」按需执行。首版每次运行一个当前索引，切换规则并成功保存会替换索引，先前的文件仍可在工作目录中找回。不会自动监听训练、删除文件或从曲线生成权重。

以来源 weights 为例，脚本在 MEDAI_EVENT_DIR 直接写入 weights-2.safetensors。仅支持单文件 Safetensors，头部不超过 8 MiB，metadata 要包含字符串 run（本批次 UUID）、step（十进制全局步数）、version（固定为 1）。支持非空稠密张量，类型为 F64/F32/F16/BF16、8/16/32/64 位有符号与无符号整数、BOOL。文件关闭后再原子发布同名追加 .sha256 的完成标记，内容为整个文件的 64 位小写十六进制摘要。每个来源、步数使用独立文件，重启勿覆盖。以下示例配合上文第 2 步合成样本使用。

```python
import hashlib, os
from pathlib import Path
import numpy as np
from safetensors.numpy import save_file

root = Path(os.environ["MEDAI_EVENT_DIR"])
run = root.name.removeprefix("medai-").removesuffix(".events")
target = root / "weights-2.safetensors"
save_file({"weight": np.array([1.25], dtype=np.float32)}, str(target),
          metadata={"run": run, "step": "2", "version": "1"})
with target.open("rb") as stream:
    digest = hashlib.file_digest(stream, "sha256").hexdigest()  # Python 3.11+
tmp = root / "weights-2.sha256.tmp"
tmp.write_text(digest, encoding="ascii")
tmp.replace(str(target) + ".sha256")
```

服务端从头读完事件，沿用上文重复步处理，指标同分按事件时间先达，同毫秒按较小步数。轮次缺失时仅展示步数。最多读取 128 页、50 万个页内合并后的点，遇到超限、事件重置或未写完请整理或等候后重试。只核对胜出步，缺文件时提示并保留原索引。同规则未改善时复核原副本。模型按元数据、张量类型、形状、连续区间、长度及摘要校验，不执行 pickle，不验证模型架构、指标真实性或训练质量。写入前要求工作目录项目硬配额生效，暂存、同步并以唯一文件名发布到工作目录根部，重新打开校验后才更新索引。并发更新冲突或中途退出可能留下未索引副本，仍计入配额，确认后可手动清理。

### 导出、找回与备份约定（#79、#90）

- 成员接口 GET /instance/training?best=<run UUID> 复核当前文件。POST 同路径，JSON 示例为 {"metric":"dice","split":"val","direction":"max","source":"weights"}。指标使用上表标准名（除 epoch、gpu），方向 min/max，划分 train/val。使用既有响应信封。data.candidate 表示指标候选，data.best 是已持久化的索引，只有 data.verified 为真时副本通过本次复核。检查 warning、duplicates，即使响应码为 0 也可能仅保留上次副本。
- #79 服务端调用 instance.TrainingBest(ctx, owner, run, nil)。best 含 run、metric、split、direction、source、value、step、epoch（可缺省）、time（事件 Unix 毫秒）、path（工作目录相对路径）、size（字节）和 sha256。文件已清理时仍可导出索引并标为不可用。仅凭索引不得下载。每次找回都要复核当前成员、运行和目录权限，经 OpenWorkDirectory 和 Scope.Raw 打开当前索引文件，按索引重新核对内容，拒绝跨账号、失效或被替换的文件。删除实例后按运行的 DirectoryID 访问闲置或复用目录。
- #90 停写后一并备份 training_runs.best_index（可空 JSON 文本）、运行与目录归属、工作目录根部 medai-best-*.safetensors 及事件目录（含源模型和完成标记）。保留项目号、属主及权限。恢复后先核实硬配额和身份映射，以当前授权账号 GET 复核文件并与备份清单比对 SHA-256、步数和大小。旧行空索引表示尚未保存。回退前保留该列和所有文件。

## 成员导出和找回（#79）

「实验档案」按实验名称筛选后，点击「导出 CSV 指标」或「导出 JSON 档案」。只导出当前已加载且匹配的运行，对比勾选不改变范围。需要更早批次时先加载较早记录。每批最多 100 次运行、64 MiB，按运行编号降序排列。每次导出在本批最新运行的工作目录根部保留一份 medai-export-<UUID>.csv 或 .json，同时下载到浏览器。可在「工作目录」核对、下载或清理文件。跨目录导出前须确认全部目录仍可访问。

- POST /instance/training?export=csv 或 export=json，正文为运行 UUID 的 JSON 数组。重复、不存在或无权访问的批次导致整批失败。成功返回附件，失败沿用错误信封。导出通过工作目录硬配额校验后暂存并发布，配额不足或未生效时不会发送成功附件。手工登记启动也复核项目硬配额，日志、事件、模型和导出共用工作目录空间。
- CSV 的 unix_ms 是 Unix 毫秒。TensorBoard 使用事件时间、划分和全局步数，按 #78 的完整读取和去重规则处理。ratio 为 0 到 1 原比例，dimensionless 为无量纲原值，count 为轮次。Compute 的 gpu 使用采样时间，gpu_ordinal 从 1 开始，percent 为整卡显存占用百分比，空值为缺样。遇到不完整事件时舍弃该运行的事件点，检查 warning 行，仍保留可读的显存样本。可能触发表格公式的名称会加前导单引号。
- JSON 数组包含运行、配置与参数、容器 Git、镜像、数据集版本、时间（RFC 3339）、状态、结束动作结果及模型索引。缺失版本表示未知。model.best.time 为事件 Unix 毫秒，size 为字节，sha256 为文件摘要，model.verified 仅表示导出时复核通过。省略命令、项目路径、原始结果消息、账号绑定和通知详情。敏感标签按常见凭据特征遮盖，请勿在名称中填写凭据。
- 「查看曲线 → 复核已存副本 → 下载最佳模型」使用 GET /instance/training?artifact=<run UUID>&sha256=<索引摘要>，无须重新启动原实例。服务端核对当前账号、运行、工作目录、索引及文件，校验通过后再按块复核并发送。模型读取无需新增磁盘配额。旧摘要、跨账号、撤权、文件被清理或内容改变时无法完成下载。网络中断或文件变化后请重新复核。
- 删除实例只解除关联，闲置和复用的工作目录仍计量。清理模型文件后历史索引保留，清理事件后无法重建原曲线。清理导出副本不会删除运行摘要或已下载到本地的文件。已删除整个目录或失去目录权限时仍可按账号权限查看档案摘要，无法通过该目录导出或找回文件。
