'use strict'
const assert = require('node:assert/strict')
const fs = require('node:fs')
const path = require('node:path')
const { execFileSync } = require('node:child_process')

const baselines = new Set(['ee4469aed8e28807a90cb33d14a51282028e195b', '322b0a9df530a6192997564e48ac4f27be6df587'])

function apply(root) {
  const commit = execFileSync('git', ['rev-parse', 'HEAD'], { cwd: root, encoding: 'utf8' }).trim()
  assert.ok(baselines.has(commit), `Unrecognized mobile Core baseline ${commit}`)
  const files = []
  const edit = (relative, before, after) => {
    const file = path.join(root, relative)
    const source = fs.readFileSync(file, 'utf8')
    assert.equal(source.split(before).length, 2, `Source anchor changed: ${relative}`)
    fs.writeFileSync(file, source.replace(before, after))
    files.push(file)
  }
  const add = (template, relative) => {
    const file = path.join(root, relative)
    fs.mkdirSync(path.dirname(file), { recursive: true })
    fs.copyFileSync(path.join(__dirname, `${template}.go.in`), file, fs.constants.COPYFILE_EXCL)
    files.push(file)
  }
  add('delivery', 'pkg/delivery/delivery.go')
  add('delivery_test', 'pkg/delivery/delivery_test.go')
  add('journal', 'pkg/db/im_mobile_delivery.go')
  add('filter', 'internal/interaction/im_mobile_delivery.go')
  add('history', 'internal/conversation_msg/im_mobile_history.go')
  add('history_test', 'internal/conversation_msg/im_mobile_history_test.go')
  add('filter_test', 'internal/interaction/im_mobile_delivery_test.go')
  add('journal_test', 'pkg/db/im_mobile_delivery_test.go')
  add('login', 'open_im_sdk/im_mobile_delivery.go')
  edit('pkg/db/db_init.go', 'type DataBase struct {', 'type DataBase struct {\nmobileDeliveryEnabled bool')
  edit('pkg/db/chat_log_model.go', 'd.tableChecker.UpdateTable(tableName)\n\t}', `d.tableChecker.UpdateTable(tableName)
		if d.mobileDeliveryEnabled { return d.installDeliveryTriggers(ctx, conversationID) }
	}`)
  const longConn = 'internal/interaction/long_conn_mgr.go'
  edit(longConn, 'import (', 'import (\n"github.com/openimsdk/openim-sdk-core/v3/pkg/delivery"')
  edit(longConn, 'type LongConnMgr struct {', 'type LongConnMgr struct {\nmobileDelivery *delivery.Client')
  edit(longConn, 'func (c *LongConnMgr) SendReqWaitResp(', 'func (c *LongConnMgr) sendReqWaitResp(')
  const loginMgr = 'open_im_sdk/userRelated.go'
  edit(loginMgr, 'import (', 'import (\n"github.com/openimsdk/openim-sdk-core/v3/pkg/delivery"')
  edit(loginMgr, 'type LoginMgr struct {', 'type LoginMgr struct {\nmobileDelivery *delivery.Client')
  edit(loginMgr, '\tu.checkSendingMessage(ctx)', `	if err := u.enableMobileDelivery(ctx); err != nil {
		_ = u.db.Close(ctx)
		u.setLoginStatus(LogoutStatus)
		return err
	}
	u.checkSendingMessage(ctx)`)
  const check = 'internal/conversation_msg/message_check.go'
  edit(check, '\tvar getSeqMessageResp msg.GetSeqMessageResp', `	if c.LongConnMgr.MobileDeliveryEnabled() {
		filtered, err := c.LongConnMgr.FilterMobileDelivery(ctx, conversationID, seqList)
		if err != nil { errHandle(seqList, list, err, messageListCallback); return }
		if len(filtered) == 0 { return }
		seqList = filtered
	}
	var getSeqMessageResp msg.GetSeqMessageResp`)
  const history = 'internal/conversation_msg/conversation.go'
  const firstGapCheck = commit === 'ee4469aed8e28807a90cb33d14a51282028e195b'
    ? '\tt = time.Now()\n\tmaxSeq, minSeq, _ := c.getMaxAndMinHaveSeqList(list)'
    : '\tt = time.Now()\n\tthisStartSeq := c.validateAndFillInternalGaps(ctx, conversationID, isReverse,'
  edit(history, firstGapCheck, `\thandledMobilePage, err := c.fillMobileHistory(ctx, conversationID, count, startTime, startSeq, isReverse, &list, messageListCallback)
	if err != nil { return nil, err }
	if !handledMobilePage {
${firstGapCheck}`)
  edit(history, '\tlog.ZDebug(ctx, "end continuity check over", "cost time", time.Since(t))', `\tlog.ZDebug(ctx, "end continuity check over", "cost time", time.Since(t))
	}`)
  edit(check, '\t\tif v, ok := getSeqMessageResp.Msgs[conversationID]; ok {', `		if c.LongConnMgr.MobileDeliveryEnabled() && getSeqMessageResp.Msgs[conversationID] == nil {
			errHandle(seqList, list, errors.New("missing mobile history response"), messageListCallback)
			return
		}
		if v, ok := getSeqMessageResp.Msgs[conversationID]; ok {`)
  edit(check, '\t\tif getSeqMessageResp.Msgs == nil {', `		if getSeqMessageResp.Msgs == nil && !c.LongConnMgr.MobileDeliveryEnabled() {`)
  const sync = 'internal/interaction/msg_sync.go'
  edit(sync, 'pullNums int64) {\n\tneedSyncSeqMap :=', 'pullNums int64) error {\n\tneedSyncSeqMap :=')
  edit(sync, '\t\tdefer func() {\n\t\t\tif err := m.db.SetAppSDKVersion', `		if err := m.syncAndTriggerReinstallMsgs(m.ctx, needSyncSeqMap, pullNums); err != nil {
			return err
		}
		if err := m.db.SetAppSDKVersion`)
  edit(sync, `				log.ZError(ctx, "SetAppSDKVersion err", err)
			}
			m.reinstalled = false
		}()
		_ = m.syncAndTriggerReinstallMsgs(m.ctx, needSyncSeqMap, pullNums)`, `			return err
		}
		m.reinstalled = false`)
  edit(sync, '\t\t_ = m.syncAndTriggerMsgs(m.ctx, needSyncSeqMap, pullNums)\n\t}\n}', '\t\treturn m.syncAndTriggerMsgs(m.ctx, needSyncSeqMap, pullNums)\n\t}\n\treturn nil\n}')
  edit(sync, '\tm.compareSeqsAndBatchSync(ctx, resp.MaxSeqs, connectPullNums)', `	if err := m.compareSeqsAndBatchSync(ctx, resp.MaxSeqs, connectPullNums); err != nil {
		log.ZWarn(ctx, "message synchronization failed", err)
		common.TriggerCmdSyncFlag(m.ctx, constant.MsgSyncFailed, m.conversationCh)
		return
	}`)
  execFileSync(process.env.GOFMT || 'gofmt', ['-w', ...new Set(files)], { cwd: root, stdio: 'inherit' })
}

if (require.main === module) apply(path.resolve(process.argv[2]))
module.exports = { apply }
