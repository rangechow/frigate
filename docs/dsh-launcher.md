# dsh 启动器契约

本文记录 v1 接口。内置 TypeScript Runtime 使用独立的 [v2 协议](dsh-integration.md#protocol)，接线见[部署指南](dsh-settings.md)。现有 v1 启动器继续按下文收发消息。两种入口均限制继承的环境变量，部署方需把 v1 依赖的凭据放在启动器自己的受管配置中。

Frigate 的 DshAdapter 启动由管理员配置的程序。程序从标准输入读取一条 JSON 行，然后调用部署环境已有的 dsh 与 dsh-remote 入口。Frigate 通过标准输出接收执行事件。执行目标、模型与资源在输入中传递，凭据由部署环境或资源引用解析。

## 输入与输出

首行输入为 RunInput，包含 run_id、purpose、agent_id、config、可选 session_id。正式执行还包含 work、comments、children、artifacts、team、agent_versions、leader、collaboration_protocol。测试执行会带 message，其长期记忆资源为空。具体字段见 [RunInput](../internal/frigate/model.go)。

[定时跟进](work-schedules.md#4-原工作跟进) 的正式执行也会带 `message`。请根据 `purpose` 区分正式工作和调试，使用 `message` 作为该轮跟进要求，原 Work 和有效评论作为背景，续接会话时也须投递本轮要求。外部 v1 启动器没有能力协商，启用前请用测试工作确认它会处理这个字段。内置 v2 Runtime 通过 `task.triggers[].content` 接收跟进要求。

| stdout 事件 | 字段与含义 |
| --- | --- |
| session | session_id，提供同一上下文中可续用的会话标识 |
| text | text，面向用户的输出 |
| tool | text，已经脱敏的工具活动 |
| diagnostic | text 或 error，执行诊断 |
| action | action 对象，提交一次受 Run 权限约束的平台操作 |
| completed | text、可选 session_id，确认一次执行已结束 |
| failed | error、可选 session_id，确认执行失败，保留原因 |
| cancelled | 可选 error，确认已停止执行 |

终态之后结束进程。Frigate 发出停止请求时会终止本次启动器的进程组。进程退出但没有终态时，Frigate 显示“状态待确认”，避免重复启动。操作人可在核实运行状态后记录实际终态。

## 协作动作

启动器可以从 dsh 工具或相应桥接层把操作转为 action 事件。每个 action 内必须有 idempotency_key 和 type。若外层事件带 request_id，Frigate 会在 stdin 回传包含相同 request_id 的 action_result，含 ok、result 或 error，供启动器关联。

| type | 参数 | 权限 |
| --- | --- | --- |
| comment | comment，含 content、可选 parent_comment_id 和 mentions | 为本次 Work 回报，队长的可执行提及限定在团队快照成员内 |
| create_child | work，含 title、description、assignee_type 和 assignee_id | 本 Work 的当前队长可创建交给成员的子 Work |
| update_work | work 和可选 work_id | 当前负责人或对应队长按其作用范围更新工作。人工确认 done |
| artifact | artifact 和可选 comment_id | 将本次执行的交付记录注册到当前 Work |
| team_activity | outcome 和 reason | 记录队长的 action、no_action 或 failed 判断 |

例如队长可发送一行 JSON：

```json
{"type":"action","request_id":"delegate-1","action":{"idempotency_key":"delegate-1","type":"comment","comment":{"content":"请给出测试结果","mentions":[{"type":"agent","id":"member-uuid"}]}}}
```

终态和协作使用结构化事件。普通文本只作输出。调试 Run 可以产生日志，其正式 Work 协作动作会被拒绝。

## 部署接线

项目包含 Frigate 侧启动、会话、取消、日志和协作契约。实际 dsh-remote 启动参数、配置映射与终态回执取决于部署方已安装的入口。启动器须确保 `cancelled` 表示远端执行确已停止，并在传回日志前删除凭据及其他敏感内容。
