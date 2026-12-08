package com.im.nativebootstrap

import com.im.nativebootstrap.chat.*
import com.im.nativebootstrap.core.AccountIdentity
import com.im.nativebootstrap.data.APIException
import com.im.nativebootstrap.media.*
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import java.io.File
import java.util.concurrent.LinkedBlockingQueue
import java.util.concurrent.TimeUnit
import java.util.concurrent.CountDownLatch
import com.google.gson.JsonElement
import com.google.gson.JsonObject
import com.google.gson.JsonParser

class ChatFeaturesTest {
    @get:Rule val temporary=TemporaryFolder()
    private val target=ChatTarget("si_test",1,"peer")
    private val conversation=ChatConversation(target,"好友","",1)
    private val image=ChatMessage("stable-media-id","[图片]",true,10,1,0,"""{"clientMsgID":"stable-media-id","contentType":102,"pictureElem":{"sourcePicture":{"url":"https://cdn.invalid/original.jpg"}}}""")
    private class Gateway(var peerResult:ChatConversation):ChatGateway {
        lateinit var events:ChatEvents
        var loginCount=0
        var sendCount=0
        var clearCount=0
        var clearResult:Result<Unit> = Result.success(Unit)
        var memberBatchCount=0
        var memberBatch:List<String> = emptyList()
        lateinit var memberBatchDone:(Result<List<ChatGroupMember>>)->Unit
        var listed:List<ChatConversation>?=null
        val offsets=mutableListOf<Int>()
        var readCount=0
        lateinit var sendDone:(Result<ChatMessage>)->Unit
        lateinit var historyDone:(Result<HistoryPage>)->Unit
        lateinit var searchDone:(Result<ChatSearchPage>)->Unit
        lateinit var reconnectDone:(Result<Unit>)->Unit
        lateinit var globalDone:(Result<ChatGlobalSearchPage>)->Unit
        var cursor:String?=null
        var mentionUsers:List<Pair<String,String>> = emptyList()
        var pinned:PinnedChatMessage?=null
        var member:ChatGroupMember?=null
        var remoteImageUrl=""
        var forwardCreates=0
        var mediaCreates=0
        var resolveEachPeer=false
        val sendCallbacks=java.util.concurrent.CopyOnWriteArrayList<(Result<ChatMessage>)->Unit>()
        var sentNotice:()->Unit={}
        val sendStarted=CountDownLatch(1)
        val foundMessages=mutableMapOf<String,ChatMessage>()
        var created=ChatMessage("sdk-id","text",true,1,1,0,"""{"clientMsgID":"sdk-id","contentType":101}""")
        override fun start(userId:String,token:String,api:String,ws:String,directory:File,events:ChatEvents,done:(Result<Unit>)->Unit) { loginCount++;this.events=events;done(Result.success(Unit)) }
        override fun conversations(offset:Int,count:Int,done:(Result<List<ChatConversation>>)->Unit) { offsets+=offset;done(Result.success(listed?.drop(offset)?.take(count) ?: listOf(peerResult))) }
        override fun history(target:ChatTarget,cursor:String?,count:Int,done:(Result<HistoryPage>)->Unit) { this.cursor=cursor;historyDone=done }
        override fun createText(text:String,target:ChatTarget)=created
        override fun createMedia(media:UploadedMedia,target:ChatTarget):ChatMessage { mediaCreates++;return created }
        override fun createMention(text:String,mentions:List<Pair<String,String>>,quote:ChatMessage?,target:ChatTarget):ChatMessage { mentionUsers=mentions;return created }
        override fun pinMessage(target:ChatTarget,pinned:PinnedChatMessage?,done:(Result<Unit>)->Unit) { this.pinned=pinned;done(Result.success(Unit)) }
        override fun send(target:ChatTarget,serialized:String,done:(Result<ChatMessage>)->Unit) { sendCount++;sendDone=done;sendCallbacks+=done;sentNotice();sendStarted.countDown() }
        override fun createForward(source:ChatMessage,snapshot:JsonObject,target:ChatTarget):ChatMessage {
            val id="forward-${++forwardCreates}"
            return created.copy(id=id,serialized=ForwardSnapshots.withSnapshot("""{"clientMsgID":"$id"}""",snapshot))
        }
        override fun find(target:ChatTarget,id:String,done:(Result<ChatMessage?>)->Unit)=done(Result.success(foundMessages[id]))
        override fun foreground(active:Boolean) {}
        override fun shutdown() {}
        override fun peer(imId:String,group:Boolean,done:(Result<ChatConversation>)->Unit)=done(Result.success(if(resolveEachPeer)peerResult.copy(target=ChatTarget("si_$imId",1,imId)) else peerResult))
        override fun reconnect(done:(Result<Unit>)->Unit) { reconnectDone=done }
        override fun clearHistory(target:ChatTarget,done:(Result<Unit>)->Unit) { clearCount++;done(clearResult) }
        override fun search(target:ChatTarget,keyword:String,types:List<Int>,page:Int,count:Int,done:(Result<ChatSearchPage>)->Unit) { searchDone=done }
        override fun searchAll(keyword:String,page:Int,count:Int,done:(Result<ChatGlobalSearchPage>)->Unit) { globalDone=done }
        override fun markRead(target:ChatTarget,done:(Result<Unit>)->Unit) { readCount++;done(Result.success(Unit)) }
        override fun groupMember(target:ChatTarget,userId:String,done:(Result<ChatGroupMember?>)->Unit)=done(Result.success(member))
        override fun groupMembers(target:ChatTarget,userIds:List<String>,done:(Result<List<ChatGroupMember>>)->Unit) { memberBatchCount++;memberBatch=userIds;memberBatchDone=done }
        override fun createRemoteImage(url:String,target:ChatTarget):ChatMessage { remoteImageUrl=url;return created }
    }
    private inner class Harness(group:Boolean=false,private val serialCallbacks:Boolean=false) {
        val root=temporary.newFolder()
        val groupTarget=ChatTarget("sg_12345678123412341234123456789abc",3,groupId="group")
        val gateway=Gateway(if(group)ChatConversation(groupTarget,"群","",1) else conversation)
        val timers=mutableListOf<Pair<Long,()->Unit>>()
        var state=ChatState()
        val emitted=LinkedBlockingQueue<ChatState>()
        var deferCallbacks=false
        val deferred=LinkedBlockingQueue<()->Unit>()
        private val testThread=Thread.currentThread()
        // 竞态用例按生产调度契约回到同一线程，不能让业务 IO 直接覆盖测试线程的状态。
        val controller=ChatController(gateway,{ if(deferCallbacks||(serialCallbacks&&Thread.currentThread()!=testThread))deferred.offer(it) else it() },{ ms,work -> timers+=ms to work },{ state=it;emitted.offer(it) })
        val directory=AccountStorage.directory(root,"https://service.invalid/api/v1","business","im")
        init {
            if(group)GroupRetention(File(directory,"group-retention.json"),AccountStorage.key("https://service.invalid/api/v1","business","im")).merge(listOf(RetentionWatermark(groupTarget.conversationId,10,1,"2026-11-13T00:00:00Z")))
            controller.start(AccountIdentity("business","im"),"https://service.invalid/api/v1","token","https://im.invalid","wss://im.invalid",root)
        }
        fun awaitState(predicate:(ChatState)->Boolean):ChatState {
            val deadline=System.nanoTime()+TimeUnit.SECONDS.toNanos(5)
            while(System.nanoTime()<deadline) {
                if(serialCallbacks&&!deferCallbacks)deferred.poll()?.invoke()
                val next=emitted.poll(if(serialCallbacks)20 else 250,TimeUnit.MILLISECONDS) ?: continue
                if(predicate(next))return next
            }
            error("expected chat state was not emitted")
        }
    }
    @Test fun cachedGroupBoundarySurvivesBackgroundFailureWithoutInterruptingHistoryOrWeakeningFilter() {
        val h=Harness(true);h.controller.open(h.gateway.peerResult)
        h.controller.attachBusiness(object:ChatBusiness {
            override val baseUrl="https://service.invalid/api/v1"
            override fun request(method:String,path:String,body:JsonObject?,query:Map<String,String>):JsonElement {
                if(path=="/im/group-retention/states")throw IllegalStateException("offline fixture")
                return JsonParser.parseString("""{"items":[],"canChat":true}""")
            }
        })
        val refreshed=h.awaitState { it.historyDiagnostic=="群历史边界刷新失败" }
        assertNull(refreshed.error)
        h.gateway.historyDone(Result.success(HistoryPage(listOf(ChatMessage("hidden","old",false,5,seq=5),ChatMessage("visible","new",false,15,seq=15)),true)))
        assertEquals(listOf("visible"),h.state.messages.map { it.id })
        assertNull(h.state.error)
        h.controller.logout()
    }
    @Test fun missingGroupBoundaryIsNotBypassedWhenRefreshFails() {
        val h=Harness(serialCallbacks=true)
        h.controller.attachBusiness(object:ChatBusiness {
            override val baseUrl="https://service.invalid/api/v1"
            override fun request(method:String,path:String,body:JsonObject?,query:Map<String,String>):JsonElement {
                if(path=="/im/group-retention/states")throw IllegalStateException("offline fixture")
                return JsonParser.parseString("""{"items":[],"canChat":true}""")
            }
        })
        h.controller.open(ChatConversation(h.groupTarget,"uncached group","",0))
        val failed=h.awaitState { it.historyDiagnostic=="群历史边界刷新失败" }
        assertTrue(failed.messages.isEmpty())
        assertEquals("暂时无法读取此群历史，请稍后重试。",failed.error)
        h.gateway.events.messages(listOf(h.groupTarget to ChatMessage("must-not-leak","hidden",false,15,seq=15)))
        assertTrue(h.state.messages.isEmpty())
        h.controller.logout()
    }
    @Test fun resolvingConversationForSettingsDoesNotOpenOrReplaceCurrentRoom() {
        val h=Harness();h.controller.open(conversation)
        val other=ChatConversation(ChatTarget("sg_other",3,groupId="other"),"其他群","",0)
        h.gateway.peerResult=other
        var result:Result<ChatConversation>?=null
        h.controller.getPeerConversation("other",true) { result=it }
        assertEquals(other,result!!.getOrThrow());assertEquals(conversation,h.state.active)
        assertTrue(h.state.messages.isEmpty())
    }
    @Test fun permissionUpdatesBlockAndUnblockInputAndIgnoreAnOldRoomResponse() {
        val h=Harness(true,serialCallbacks=true);h.controller.open(h.gateway.peerResult)
        val entered=CountDownLatch(1);val release=CountDownLatch(1)
        var blocked=true;var delayOld=false
        h.controller.attachBusiness(object:ChatBusiness {
            override val baseUrl="https://service.invalid/api/v1"
            override fun request(method:String,path:String,body:JsonObject?,query:Map<String,String>):JsonElement {
                if(path.startsWith("/im/groups/by-im/")) {
                    if(delayOld) { entered.countDown();check(release.await(5,TimeUnit.SECONDS)) }
                    return JsonParser.parseString("""{"canChat":${!blocked},"denyReason":"member_muted","role":"admin"}""")
                }
                if(path.startsWith("/im/peers/"))return JsonParser.parseString("""{"canChat":true}""")
                return JsonParser.parseString("""{"items":[]}""")
            }
        })
        h.controller.refreshSendPermission()
        assertEquals("admin",h.awaitState { it.sendBlockedReason=="您已被禁言" }.groupRole)
        blocked=false;h.controller.refreshSendPermission()
        h.awaitState { !it.permissionLoading&&it.sendBlockedReason==null&&it.groupRole=="admin" }
        blocked=true;delayOld=true;h.controller.refreshSendPermission();assertTrue(entered.await(5,TimeUnit.SECONDS))
        h.controller.open(conversation)
        h.awaitState { it.active==conversation&&!it.permissionLoading }
        h.deferCallbacks=true
        release.countDown()
        val late=h.deferred.poll(5,TimeUnit.SECONDS)
        assertNotNull(late);late!!.invoke()
        assertEquals(conversation,h.state.active);assertNull(h.state.sendBlockedReason)
    }
    @Test fun removedGroupReplacesInputInsteadOfShowingPermissionToast() {
        val h=Harness(true,serialCallbacks=true)
        h.controller.open(h.gateway.peerResult)
        h.controller.attachBusiness(object:ChatBusiness {
            override val baseUrl="https://service.invalid/api/v1"
            override fun request(method:String,path:String,body:JsonObject?,query:Map<String,String>):JsonElement {
                if(path.startsWith("/im/groups/by-im/")) throw APIException("群聊不存在或无权访问",404)
                return JsonParser.parseString("""{"items":[]}""")
            }
        })
        h.controller.refreshSendPermission()
        val removed=h.awaitState { it.sendBlockedReason=="你已被移出群聊" }
        assertNull(removed.error)
        assertFalse(removed.permissionLoading)
        h.controller.attachBusiness(object:ChatBusiness {
            override val baseUrl="https://service.invalid/api/v1"
            override fun request(method:String,path:String,body:JsonObject?,query:Map<String,String>):JsonElement {
                if(path.startsWith("/im/groups/by-im/")) return JsonParser.parseString("""{"canChat":false,"denyReason":"not_member","businessGroupId":"qun_x"}""")
                return JsonParser.parseString("""{"items":[]}""")
            }
        })
        h.controller.refreshSendPermission()
        val stated=h.awaitState { it.sendBlockedReason=="你已被移出群聊"&&it.permissionLoading==false }
        assertNull(stated.error)
    }
    @Test fun visibleMemberLookupBatchesOnlyVisibleIdsAndDoesNotRefetchCachedSenders() {
        val h=Harness(true);h.controller.open(h.gateway.peerResult)
        h.controller.loadVisibleGroupMembers(listOf("one","one","two"))
        assertEquals(listOf("one","two"),h.gateway.memberBatch);assertEquals(1,h.gateway.memberBatchCount)
        h.controller.loadVisibleGroupMembers(listOf("three"))
        assertEquals(1,h.gateway.memberBatchCount)
        h.gateway.memberBatchDone(Result.success(listOf(ChatGroupMember("one","owner",false,"群主"))))
        assertEquals(listOf("three"),h.gateway.memberBatch);assertEquals(2,h.gateway.memberBatchCount)
        h.gateway.memberBatchDone(Result.success(listOf(ChatGroupMember("three","admin",false,"管理员"))))
        h.controller.loadVisibleGroupMembers(listOf("one","two","three"))
        assertEquals(2,h.gateway.memberBatchCount)
        assertEquals(setOf("one","three"),h.state.groupMembers.keys)
        h.controller.closeRoom();h.gateway.memberBatchDone(Result.success(listOf(ChatGroupMember("late","owner",false))))
        assertNull(h.state.active);assertFalse(h.state.groupMembers.containsKey("late"))
    }
    @Test fun ownConversationClearRejectsPendingBeforeAnyRemoteMutation() {
        val h=Harness(true);h.controller.open(h.gateway.peerResult);assertTrue(h.controller.send("pending"))
        var mutations=0
        h.controller.attachBusiness(object:ChatBusiness {
            override val baseUrl="https://service.invalid/api/v1"
            override fun request(method:String,path:String,body:JsonObject?,query:Map<String,String>):JsonElement { if(method=="POST")mutations++;return JsonParser.parseString("""{"items":[]}""") }
        })
        var result:Result<Unit>?=null
        h.controller.clearOwnConversation(h.gateway.peerResult) { result=it }
        assertTrue(result!!.isFailure);assertEquals(0,mutations);assertEquals(0,h.gateway.clearCount)
    }
    @Test fun ownClearKeepsItsLockAcrossRemoteRequestAndReportsLocalFailureHonestly() {
        val h=Harness(true);h.controller.open(h.gateway.peerResult)
        val entered=CountDownLatch(1);val release=CountDownLatch(1);val done=CountDownLatch(1)
        var requestBody:JsonObject?=null;var result:Result<Unit>?=null
        h.gateway.clearResult=Result.failure(IllegalStateException("local disk unavailable"))
        h.controller.attachBusiness(object:ChatBusiness {
            override val baseUrl="https://service.invalid/api/v1"
            override fun request(method:String,path:String,body:JsonObject?,query:Map<String,String>):JsonElement=when {
                path.startsWith("/im/groups/by-im/") -> JsonParser.parseString("""{"businessGroupId":"business-group"}""")
                path=="/im/conversation-messages/clear" -> { requestBody=body;entered.countDown();check(release.await(5,TimeUnit.SECONDS));JsonObject() }
                else -> JsonParser.parseString("""{"items":[]}""")
            }
        })
        h.controller.clearOwnConversation(h.gateway.peerResult) { result=it;done.countDown() }
        assertTrue(entered.await(5,TimeUnit.SECONDS))
        assertFalse(h.controller.send("must not race the clear"));assertEquals(0,h.gateway.sendCount)
        release.countDown();assertTrue(done.await(5,TimeUnit.SECONDS))
        assertEquals("business-group",requestBody!!.get("peerId").asString);assertEquals("group",requestBody!!.get("peerType").asString)
        assertTrue(result!!.isFailure);assertTrue(result!!.exceptionOrNull()!!.message!!.contains("远端记录已清理"));assertEquals(1,h.gateway.clearCount)
    }
    @Test fun adminRecallPreservesReasonAndResolvesTheBusinessGroupId() {
        val h=Harness(true);h.controller.open(h.gateway.peerResult)
        var bodySent:JsonObject?=null
        h.controller.attachBusiness(object:ChatBusiness {
            override val baseUrl="https://service.invalid/api/v1"
            override fun request(method:String,path:String,body:JsonObject?,query:Map<String,String>):JsonElement=when {
                path.startsWith("/im/groups/by-im/") -> JsonParser.parseString("""{"businessGroupId":"business-group","role":"admin"}""")
                path=="/im/messages/recall" -> { bodySent=body;JsonObject() }
                else -> JsonParser.parseString("""{"items":[]}""")
            }
        })
        val done=CountDownLatch(1)
        h.controller.recallMessage(ChatMessage("client-id","文字",false,1,seq=15),"  重复内容  ") { assertTrue(it.isSuccess);done.countDown() }
        assertTrue(done.await(5,TimeUnit.SECONDS));assertEquals("重复内容",bodySent!!.get("reason").asString);assertEquals("business-group",bodySent!!.get("peerId").asString);assertEquals("client-id",bodySent!!.get("clientMsgId").asString)
    }
    @Test fun ownMessageWithLateSeqOffersRecallAndResolvesSdkSeqBeforeRealRequest() {
        val h=Harness();h.controller.open(conversation.copy(target=ChatTarget("si_valid",1,"12345678123412341234123456789abc")))
        val pending=ChatMessage("late-seq","待撤回",true,1,2,0,"""{"contentType":101,"textElem":{"content":"待撤回"}}""")
        h.gateway.historyDone(Result.success(HistoryPage(listOf(pending),true)))
        h.gateway.foundMessages[pending.id]=pending.copy(seq=25)
        var sent:JsonObject?=null
        h.controller.attachBusiness(object:ChatBusiness {
            override val baseUrl="https://service.invalid/api/v1"
            override fun request(method:String,path:String,body:JsonObject?,query:Map<String,String>):JsonElement {
                if(path.startsWith("/im/groups/by-im/"))return JsonParser.parseString("""{"businessGroupId":"business-group","canChat":true}""")
                if(path=="/im/messages/recall") { assertEquals("POST",method);sent=body;return JsonObject() }
                return JsonParser.parseString("""{"items":[]}""")
            }
        })
        var menu:ChatMessageMenu?=null
        h.controller.loadMessageMenu(pending) { menu=it.getOrThrow() }
        assertTrue(menu!!.canRecall)
        val done=CountDownLatch(1);var result:Result<Unit>?=null
        h.controller.performAction(pending,ChatAction.RECALL) { result=it;done.countDown() }
        assertTrue(done.await(5,TimeUnit.SECONDS));assertTrue(result!!.isSuccess)
        assertEquals(25L,sent!!.get("seq").asLong)
        assertEquals(pending.id,sent!!.get("clientMsgId").asString)
        assertEquals("12345678-1234-1234-1234-123456789abc",sent!!.get("peerId").asString)
        assertEquals("你撤回了一条消息",h.state.messages.first { it.id==pending.id }.text)
    }
    @Test fun recallFallsBackToSameIdRecentHistoryButNeverSubmitsMissingSeqOrTreatsRejectionAsSuccess() {
        listOf(0L,28L).forEach { syncedSeq ->
            val h=Harness();h.controller.open(conversation.copy(target=ChatTarget("si_valid",1,"12345678123412341234123456789abc")))
            val pending=ChatMessage("history-seq","保留原文",true,1,2,0,"""{"contentType":101,"textElem":{"content":"保留原文"}}""")
            h.gateway.historyDone(Result.success(HistoryPage(listOf(pending),true)))
            h.gateway.foundMessages[pending.id]=pending
            val requests=java.util.concurrent.CopyOnWriteArrayList<JsonObject>()
            h.controller.attachBusiness(object:ChatBusiness {
                override val baseUrl="https://service.invalid/api/v1"
                override fun request(method:String,path:String,body:JsonObject?,query:Map<String,String>):JsonElement {
                    if(path.startsWith("/im/groups/by-im/"))return JsonParser.parseString("""{"businessGroupId":"business-group","canChat":true}""")
                    if(path=="/im/messages/recall") { requests+=body!!.deepCopy();error("server rejected recall") }
                    return JsonParser.parseString("""{"items":[]}""")
                }
            })
            val done=CountDownLatch(1);var result:Result<Unit>?=null
            h.controller.performAction(pending,ChatAction.RECALL) { result=it;done.countDown() }
            assertNull(result)
            // 不得误用另一条消息的 seq；只接受 clientMsgID 完全一致的历史记录。
            h.gateway.historyDone(Result.success(HistoryPage(listOf(pending.copy(id="different",seq=99),pending.copy(seq=syncedSeq)),true)))
            assertTrue(done.await(5,TimeUnit.SECONDS));assertTrue(result!!.isFailure)
            assertEquals(if(syncedSeq>0)1 else 0,requests.size)
            if(syncedSeq>0)assertEquals(syncedSeq,requests.single().get("seq").asLong)
            assertEquals("保留原文",h.state.messages.first { it.id==pending.id }.text)
        }
    }
    @Test fun inviteAcceptanceEncodesTheOpaqueTokenAndRequiresAnExplicitNextAction() {
        val h=Harness();var acceptedPath=""
        h.controller.attachBusiness(object:ChatBusiness {
            override val baseUrl="https://service.invalid/api/v1"
            override fun request(method:String,path:String,body:JsonObject?,query:Map<String,String>):JsonElement {
                if(path.startsWith("/group-invitations/")) { acceptedPath=path;return JsonParser.parseString("""{"nextAction":"pending_approval"}""") }
                return JsonParser.parseString("""{"items":[]}""")
            }
        })
        val done=CountDownLatch(1);var result:Result<ChatInviteResult>?=null
        h.controller.acceptGroupInvite("opaque/token+value") { result=it;done.countDown() }
        assertTrue(done.await(5,TimeUnit.SECONDS));assertEquals("/group-invitations/opaque%2Ftoken%2Bvalue/accept",acceptedPath);assertEquals("pending_approval",result!!.getOrThrow().nextAction)
        assertEquals(0,h.gateway.sendCount)
    }
    @Test fun batchMediaUsesStableDurableOutboxAndDoesNotClaimAcceptanceEarly() {
        val h=Harness();h.gateway.created=image
        val local=LocalMedia(File(h.root,"selected.jpg"),"a.jpg","image/jpeg",MediaKind.IMAGE)
        val results=mutableListOf<Result<ChatMessage>>()
        h.controller.sendToPeer("peer",false,UploadedMedia(local,"https://cdn.invalid/original.jpg")) { results+=it }
        assertTrue(results.isEmpty());assertEquals(1,h.gateway.sendCount)
        assertTrue(File(h.directory,"app-outbox.json").readText().contains("original.jpg"))
        assertEquals(OutboxState.SENDING,h.state.outbox.single().state)
        h.gateway.sendDone(Result.success(image.copy(status=2,seq=15)))
        assertTrue(results.single().isSuccess);assertEquals("stable-media-id",results.single().getOrThrow().id)
    }
    @Test fun recordingQueuesLocalVideoBeforeMetadataOrUploadAndHandoffsOneSdkIdWithPlayableCopy() {
        val h=Harness();h.controller.open(conversation)
        val source=File(h.root,"recorded.mp4").apply { writeBytes(byteArrayOf(1,5,9,13)) }
        val metadataEntered=CountDownLatch(1);val metadataRelease=CountDownLatch(1)
        val uploadEntered=CountDownLatch(1);val uploadRelease=CountDownLatch(1)
        val uploadedKinds=java.util.concurrent.CopyOnWriteArrayList<MediaKind>()
        val video=ChatMessage("stable-sdk-video","[视频]",true,10,1,0,"""{"clientMsgID":"stable-sdk-video","contentType":104,"videoElem":{"videoUrl":"https://cdn.invalid/recorded.mp4","snapshotUrl":"https://cdn.invalid/cover.jpg","duration":12,"snapshotWidth":360,"snapshotHeight":640}}""")
        h.gateway.created=video
        h.controller.attachBusiness(object:ChatBusiness {
            override val baseUrl="https://service.invalid/api/v1"
            override fun request(method:String,path:String,body:JsonObject?,query:Map<String,String>)=JsonParser.parseString("""{"canChat":true}""")
            override fun prepareMedia(media:LocalMedia):LocalMedia {
                metadataEntered.countDown();check(metadataRelease.await(5,TimeUnit.SECONDS))
                val cover=File(media.file.parentFile,media.file.nameWithoutExtension+".cover.jpg").apply { writeBytes(byteArrayOf(2,4,6)) }
                return media.copy(duration=12,width=360,height=640,snapshot=cover)
            }
            override fun uploadMedia(media:LocalMedia):UploadedMedia {
                uploadedKinds+=media.kind
                if(media.kind==MediaKind.VIDEO) { uploadEntered.countDown();check(uploadRelease.await(5,TimeUnit.SECONDS)) }
                return UploadedMedia(media,if(media.kind==MediaKind.VIDEO)"https://cdn.invalid/recorded.mp4" else "https://cdn.invalid/cover.jpg")
            }
        })
        var queued:Boolean?=null
        assertTrue(h.controller.sendMedia(LocalMedia(source,"recorded.mp4","video/mp4",MediaKind.VIDEO)) { queued=it })
        assertEquals(true,queued)
        assertTrue(metadataEntered.await(5,TimeUnit.SECONDS))
        val local=h.state.mediaUploads.single()
        assertEquals(MediaKind.VIDEO,local.kind)
        assertEquals(local.id,h.state.messages.single().id)
        assertTrue(local.media().file.isFile)
        assertEquals(0,h.gateway.mediaCreates);assertEquals(0,h.gateway.sendCount)
        assertFalse(h.state.uploading)
        metadataRelease.countDown();assertTrue(uploadEntered.await(5,TimeUnit.SECONDS))
        assertEquals(104,MessageContents.parse(h.state.messages.single().serialized).type)
        assertEquals(0,h.gateway.sendCount)
        uploadRelease.countDown()
        assertTrue(h.gateway.sendStarted.await(5,TimeUnit.SECONDS))
        h.awaitState { it.outbox.singleOrNull()?.id==video.id }
        assertEquals(listOf(MediaKind.VIDEO,MediaKind.IMAGE),uploadedKinds.toList())
        assertEquals(1,h.gateway.mediaCreates);assertEquals(1,h.gateway.sendCount)
        assertTrue(h.state.mediaUploads.isEmpty())
        assertEquals(OutboxState.SENDING,h.state.outbox.single().state)
        assertEquals(1,h.state.messages.count { it.id==video.id })
        assertArrayEquals(byteArrayOf(1,5,9,13),h.state.localSentMedia.getValue(video.id).file.readBytes())
        assertTrue(h.state.localSentMedia.getValue(video.id).snapshot!!.isFile)
        h.controller.start(AccountIdentity("business","im"),"https://service.invalid/api/v1","token","https://im.invalid","wss://im.invalid",h.root)
        assertTrue(h.state.localSentMedia.getValue(video.id).file.isFile)
        assertEquals(1,h.gateway.mediaCreates)
        assertEquals(1,h.gateway.sendCount)
    }
    @Test fun videoCoverRetryReusesUploadedVideoAndNeverClaimsServerAcceptance() {
        val h=Harness();h.controller.open(conversation)
        val source=File(h.root,"clip.mp4").apply { writeBytes(byteArrayOf(4,3,2,1)) }
        val cover=File(h.root,"clip.jpg").apply { writeBytes(byteArrayOf(1,2)) }
        var videoUploads=0;var coverUploads=0
        h.controller.attachBusiness(object:ChatBusiness {
            override val baseUrl="https://service.invalid/api/v1"
            override fun request(method:String,path:String,body:JsonObject?,query:Map<String,String>)=JsonParser.parseString("""{"canChat":true}""")
            override fun uploadMedia(media:LocalMedia):UploadedMedia {
                if(media.kind==MediaKind.VIDEO) { videoUploads++;return UploadedMedia(media,"https://cdn.invalid/clip.mp4") }
                coverUploads++;if(coverUploads==1)error("cover network unavailable")
                return UploadedMedia(media,"https://cdn.invalid/clip.jpg")
            }
        })
        assertTrue(h.controller.sendMedia(LocalMedia(source,"clip.mp4","video/mp4",MediaKind.VIDEO,duration=4,width=360,height=640,snapshot=cover)))
        h.awaitState { it.mediaUploads.singleOrNull()?.state==MediaUploadState.FAILED }
        val failed=h.state.mediaUploads.single()
        assertEquals("https://cdn.invalid/clip.mp4",failed.remoteUrl)
        assertTrue(failed.media().file.isFile);assertTrue(failed.media().snapshot!!.isFile)
        assertEquals(0,h.gateway.sendCount)
        h.controller.retryImageUpload(failed.id)
        assertTrue(h.gateway.sendStarted.await(5,TimeUnit.SECONDS))
        assertEquals(1,videoUploads);assertEquals(2,coverUploads)
        assertEquals(1,h.gateway.mediaCreates)
        assertEquals(OutboxState.SENDING,h.state.outbox.single().state)
        assertEquals(1,h.state.outbox.single().message.status)
    }
    @Test fun batchTimeoutReportsUncertainOnceAndNeverBlindlyResends() {
        val h=Harness();val results=mutableListOf<Result<ChatMessage>>()
        h.controller.sendToPeer("peer",false,"hello") { results+=it }
        h.timers.last { it.first==30_000L }.second()
        assertTrue(results.single().isFailure)
        assertEquals(OutboxState.UNCERTAIN,h.state.outbox.single().state)
        h.gateway.sendDone(Result.success(h.gateway.created.copy(status=2,seq=12)))
        assertEquals(1,results.size);assertEquals(1,h.gateway.sendCount)
        assertEquals(OutboxState.ACCEPTED,h.state.outbox.single().state)
    }
    @Test fun onlyRealtimeNonMineMessagesNotifyAndDuplicatesAreCoalesced() {
        val h=Harness();val notifications=mutableListOf<String>()
        h.controller.attachIncoming { notifications+=it.id }
        val incoming=ChatMessage("incoming","你好",false,1)
        h.gateway.events.messages(listOf(target to incoming))
        assertTrue(notifications.isEmpty())
        h.gateway.events.liveMessages(listOf(target to incoming,target to incoming,target to incoming.copy(id="mine",mine=true)))
        assertEquals(listOf("incoming"),notifications)
        h.controller.logout();h.gateway.events.liveMessages(listOf(target to incoming.copy(id="late-account")))
        assertEquals(listOf("incoming"),notifications)
    }
    @Test fun groupFilteringPreservesOriginalSdkHistoryCursorAndSearchBoundary() {
        val h=Harness(true);h.controller.open(h.gateway.peerResult)
        val hidden=ChatMessage("hidden","old",false,9,seq=9)
        h.gateway.historyDone(Result.success(HistoryPage(listOf(hidden),false)))
        assertTrue(h.state.messages.isEmpty());assertFalse(h.state.historyEnd)
        h.controller.loadHistory();assertEquals("hidden",h.gateway.cursor)
        var found:ChatSearchPage?=null
        h.controller.searchPeerMessages("group",true,"test",emptyList(),1,40) { found=it.getOrThrow() }
        h.gateway.searchDone(Result.success(ChatSearchPage(listOf(hidden,hidden.copy(id="boundary",seq=10)),1,false)))
        assertEquals(listOf("boundary"),found!!.messages.map { it.id });assertFalse(found!!.end)
    }
    @Test fun searchReadsServerHistoryAfterTheLocalIndexEnds() {
        val h=Harness(true)
        var found:ChatSearchPage?=null
        h.controller.searchPeerMessages("group",true,"开会",emptyList(),1,40) { found=it.getOrThrow() }
        h.gateway.searchDone(Result.success(ChatSearchPage(emptyList(),1,true)))
        val server=ChatMessage("server","明天开会",false,100,seq=20,sender="群主")
        val noise=ChatMessage("noise","无关内容",false,90,seq=19)
        val hidden=ChatMessage("hidden","开会",false,50,seq=5)
        val revoked=ChatMessage("gone","开会",false,80,status=4,seq=18)
        h.gateway.historyDone(Result.success(HistoryPage(listOf(server,noise,hidden,revoked),true)))
        assertEquals(listOf("server"),found!!.messages.map { it.id })
        assertTrue(found!!.end)
    }
    @Test fun fullLocalPageIsReturnedBeforeServerHistory() {
        val h=Harness(true)
        var first:ChatSearchPage?=null
        h.controller.searchPeerMessages("group",true,"开会",emptyList(),1,1) { first=it.getOrThrow() }
        h.gateway.searchDone(Result.success(ChatSearchPage(listOf(ChatMessage("local","开会",false,200,seq=30)),1,true)))
        assertEquals(listOf("local"),first!!.messages.map { it.id });assertFalse(first!!.end)
        var second:ChatSearchPage?=null
        h.controller.searchPeerMessages("group",true,"开会",emptyList(),2,1) { second=it.getOrThrow() }
        h.gateway.historyDone(Result.success(HistoryPage(listOf(ChatMessage("older","昨天开会",false,100,seq=20)),true)))
        assertEquals(listOf("older"),second!!.messages.map { it.id });assertTrue(second!!.end)
    }
    @Test fun derivedSearchFilterSkipsLocalPagesWithoutMatches() {
        val h=Harness(true)
        var found:ChatSearchPage?=null
        h.controller.searchPeerMessages("group",true,"开会",listOf(101),1,1,{ it.text.contains("开会") }) { found=it.getOrThrow() }
        h.gateway.searchDone(Result.success(ChatSearchPage(listOf(ChatMessage("noise","无关",false,200,seq=30,contentType=101)),1,false)))
        h.gateway.searchDone(Result.success(ChatSearchPage(listOf(ChatMessage("hit","开会",false,100,seq=20,contentType=101)),2,false)))
        assertEquals(listOf("hit"),found!!.messages.map { it.id });assertFalse(found!!.end)
    }
    @Test fun globalSearchRanksExactTextBeforeNewerPartialMatches() {
        val h=Harness()
        var result:ChatGlobalSearchPage?=null
        h.controller.searchAllMessages("hello",1,60) { result=it.getOrThrow() }
        val exact=ChatGlobalHit(h.gateway.peerResult,ChatMessage("exact","hello",false,1,seq=1))
        val partial=ChatGlobalHit(h.gateway.peerResult,ChatMessage("partial","hello there",false,2,seq=2))
        h.gateway.globalDone(Result.success(ChatGlobalSearchPage(listOf(partial,exact),1,true)))
        assertEquals(listOf("exact","partial"),result!!.hits.map { it.message.id })
    }
    @Test fun reconnectNeverRequestsAnotherLoginAndDoesNotPretendConnected() {
        val h=Harness();var result:Result<Unit>?=null
        h.controller.reconnect { result=it }
        assertEquals(ConnectionState.CONNECTING,h.state.connection);assertNull(result)
        h.gateway.reconnectDone(Result.success(Unit))
        assertTrue(result!!.isSuccess);assertEquals(ConnectionState.CONNECTING,h.state.connection)
        assertEquals(1,h.gateway.loginCount)
        h.gateway.events.connection(ConnectionState.CONNECTED)
        assertEquals(ConnectionState.CONNECTED,h.state.connection)
    }
    @Test fun localClearCannotEraseUnconfirmedOutbox() {
        val h=Harness();h.controller.open(conversation);assertTrue(h.controller.send("text"))
        var result:Result<Unit>?=null
        h.controller.clearConversation(conversation) { result=it }
        assertTrue(result!!.isFailure);assertEquals(0,h.gateway.clearCount)
        assertEquals(OutboxState.SENDING,h.state.outbox.single().state)
    }
    @Test fun currentForegroundRoomAndMutedConversationsDoNotNotify() {
        val h=Harness();val ids=mutableListOf<String>();h.controller.attachIncoming { ids+=it.id }
        h.controller.open(conversation);h.controller.foreground(true)
        h.gateway.events.liveMessages(listOf(target to ChatMessage("viewed","hello",false,1)))
        assertTrue(ids.isEmpty())
        h.controller.foreground(false)
        h.gateway.events.liveMessages(listOf(target to ChatMessage("background","hello",false,1)))
        assertEquals(listOf("background"),ids)
        h.gateway.events.conversations(listOf(conversation.copy(muted=true,time=99)))
        h.gateway.events.liveMessages(listOf(target to ChatMessage("muted","hello",false,1)))
        assertEquals(listOf("background"),ids)
    }
    @Test fun mentionUsesSdkUserIdsAndDoesNotTreatPlainAtTextAsReceipt() {
        val h=Harness(true);h.controller.open(h.gateway.peerResult)
        val other=ChatMessage("other","你好",false,1,2,12,"""{"contentType":101,"sendID":"member-im","textElem":{"content":"你好"}}""","成员")
        h.controller.performAction(other,ChatAction.MENTION) { assertTrue(it.isSuccess) }
        assertEquals("member-im",h.state.mentions.single().userId)
        assertTrue(h.controller.send("@成员 收到"))
        assertEquals(listOf("member-im" to "成员"),h.gateway.mentionUsers)
        assertTrue(h.state.mentions.isEmpty())
    }
    @Test fun selfPinUpdatesConversationWithoutSendingSharedMessage() {
        val h=Harness();h.controller.open(conversation)
        val message=ChatMessage("pinned-id","置顶内容",false,1,2,3,"""{"contentType":101,"textElem":{"content":"置顶内容"}}""","好友")
        var done:Result<Unit>?=null
        h.controller.performAction(message,ChatAction.PIN_SELF) { done=it }
        assertTrue(done!!.isSuccess);assertEquals("self",h.gateway.pinned!!.scope)
        assertEquals("pinned-id",h.state.active!!.pinnedMessage!!.clientMsgID)
        assertEquals(0,h.gateway.sendCount)
        h.controller.performAction(message,ChatAction.UNPIN) { done=it }
        assertTrue(done!!.isSuccess);assertNull(h.state.active!!.pinnedMessage)
    }
    @Test fun blockedSharedPinPermissionDoesNotBlockFollowingSerialControllerAction() {
        val h=Harness()
        val peer="12345678123412341234123456789abc"
        h.controller.open(conversation.copy(target=ChatTarget("si_$peer",1,peer)))
        val entered=CountDownLatch(1);val release=CountDownLatch(1)
        h.controller.attachBusiness(object:ChatBusiness {
            override val baseUrl="https://service.invalid/api/v1"
            override fun request(method:String,path:String,body:JsonObject?,query:Map<String,String>):JsonElement {
                if(path.startsWith("/im/peers/")) { entered.countDown();check(release.await(5,TimeUnit.SECONDS));return JsonParser.parseString("""{"canChat":false}""") }
                return JsonParser.parseString("""{"items":[]}""")
            }
        })
        val message=ChatMessage("pin","置顶",true,1,2,20,"""{"contentType":101,"textElem":{"content":"置顶"}}""")
        val serial=java.util.concurrent.Executors.newSingleThreadExecutor()
        val selfDone=CountDownLatch(1);val sharedDone=CountDownLatch(1)
        var selfResult:Result<Unit>?=null;var sharedResult:Result<Unit>?=null
        try {
            serial.execute { h.controller.performAction(message,ChatAction.PIN_SHARED) { sharedResult=it;sharedDone.countDown() } }
            assertTrue(entered.await(5,TimeUnit.SECONDS))
            serial.execute { h.controller.performAction(message,ChatAction.PIN_SELF) { selfResult=it;selfDone.countDown() } }
            assertTrue(selfDone.await(1,TimeUnit.SECONDS))
            assertTrue(selfResult!!.isSuccess);assertNull(sharedResult)
            assertEquals("self",h.gateway.pinned!!.scope)
            release.countDown();assertTrue(sharedDone.await(5,TimeUnit.SECONDS))
            assertTrue(sharedResult!!.isFailure);assertEquals("self",h.gateway.pinned!!.scope)
            assertEquals(0,h.gateway.sendCount)
        } finally { release.countDown();serial.shutdownNow() }
    }
    @Test fun refreshUpdatesReadAndMuteFieldsEvenWhenLatestMessageTimeHasNotChanged() {
        val old=conversation.copy(preview="",unread=5,muted=false)
        val refreshed=conversation.copy(preview="当前消息",unread=0,muted=true)
        assertEquals(refreshed,mergeConversations(listOf(old),listOf(refreshed)).single())
        assertEquals(old.copy(time=99),mergeConversations(listOf(old.copy(time=99)),listOf(refreshed)).single())
    }
    @Test fun refreshWithoutLatestMessageKeepsKnownMessageForInstantRoomSeed() {
        val latest=ChatMessage("latest","最新消息",false,10,2,1,"""{"clientMsgID":"latest","contentType":101}""")
        val old=conversation.copy(latestMessage=latest)
        val refreshed=conversation.copy(latestMessage=null,unread=0)
        assertEquals(latest,mergeConversations(listOf(old),listOf(refreshed)).single().latestMessage)
    }
    @Test fun markAllReadTraversesEverySdkPageInsteadOfOnlyLoadedConversations() {
        val h=Harness()
        h.gateway.listed=(0..204).map { conversation.copy(target=ChatTarget("si_$it",1,"peer"),unread=1) }
        var result:Result<String>?=null
        h.controller.markAllConversationsRead { result=it }
        assertTrue(result!!.isSuccess);assertEquals(205,h.gateway.readCount)
        assertEquals(listOf(0,100,200),h.gateway.offsets.takeLast(3))
    }
    @Test fun globalSearchUsesSdkWholeStoreAndKeepsRawPageEndAfterRetentionFiltering() {
        val h=Harness(true)
        val group=h.gateway.peerResult
        var result:ChatGlobalSearchPage?=null
        h.controller.searchAllMessages("hello",2,60) { result=it.getOrThrow() }
        h.gateway.globalDone(Result.success(ChatGlobalSearchPage(listOf(ChatGlobalHit(group,ChatMessage("old","hello",false,1,seq=9)),ChatGlobalHit(group,ChatMessage("new","hello",false,1,seq=10))),2,false)))
        assertEquals(listOf("new"),result!!.hits.map { it.message.id });assertEquals(2,result!!.page);assertFalse(result!!.end)
    }
    @Test fun clearAllChecksOutboxBeforeBusinessRequestAndOnlyCallsCurrentAccountClear() {
        val queue=LinkedBlockingQueue<()->Unit>();val cleared=mutableListOf<JsonObject>()
        var latest=ChatState()
        val gateway=Gateway(conversation)
        val controller=ChatController(gateway,{ queue.put(it) },{ _,_ -> },{ latest=it })
        val root=temporary.newFolder()
        controller.start(AccountIdentity("business","im"),"https://service.invalid/api/v1","token","https://im.invalid","wss://im.invalid",root)
        fun until(condition:()->Boolean) {
            val deadline=System.nanoTime()+TimeUnit.SECONDS.toNanos(5)
            while(!condition()&&System.nanoTime()<deadline)queue.poll(100,TimeUnit.MILLISECONDS)?.invoke()
            assertTrue(condition())
        }
        until { latest.ready }
        controller.open(conversation);assertTrue(controller.send("pending"))
        controller.attachBusiness(object:ChatBusiness {
            override val baseUrl="https://service.invalid/api/v1"
            override fun request(method:String,path:String,body:JsonObject?,query:Map<String,String>):JsonElement {
                assertEquals("POST",method);assertEquals("/im/conversation-messages/clear",path)
                synchronized(cleared) { cleared+=body!!.deepCopy() }
                return JsonParser.parseString("{\"ok\":true}")
            }
        })
        val other=conversation.copy(target=ChatTarget("si_other",1,"12345678123412341234123456789abc"))
        gateway.listed=listOf(conversation,other)
        var result:Result<String>?=null
        controller.clearAllConversations { result=it }
        until { result!=null }
        assertTrue(result!!.isSuccess);assertEquals(1,cleared.size);assertEquals(1,gateway.clearCount)
        assertEquals("c2c",cleared.single().get("peerType").asString)
        assertEquals("12345678-1234-1234-1234-123456789abc",cleared.single().get("peerId").asString)
        assertEquals(OutboxState.SENDING,latest.outbox.single().state)
    }
    @Test fun directForwardClosesPickerAfterLocalDurabilityAndDoesNotWaitForRecipientAcks() {
        val h=Harness();h.controller.open(conversation)
        val entered=CountDownLatch(1);val release=CountDownLatch(1);val sent=CountDownLatch(2)
        h.gateway.resolveEachPeer=true
        h.gateway.sentNotice={ sent.countDown() }
        h.controller.attachBusiness(object:ChatBusiness {
            override val baseUrl="https://service.invalid/api/v1"
            override fun request(method:String,path:String,body:JsonObject?,query:Map<String,String>):JsonElement {
                entered.countDown();check(release.await(5,TimeUnit.SECONDS))
                return JsonParser.parseString("""{"canChat":true,"imUserId":"${path.substringAfterLast('/')}"}""")
            }
        })
        val text=ChatMessage("source","hello",true,1,2,2,"""{"contentType":101,"textElem":{"content":"hello"}}""")
        val targets=listOf("first","second").map { ChatForwardTarget(it,it,"contact",businessUserId=it) }
        var result:Result<ChatForwardResult>?=null
        h.controller.submitForward(listOf(text),ChatForwardSelection(targets),done={ result=it })
        assertTrue(result!!.getOrThrow().queued)
        assertEquals("",h.state.forwardSuccessId)
        assertTrue(File(h.directory,"pending-forwards.json").isFile)
        assertTrue(entered.await(5,TimeUnit.SECONDS));assertEquals(0,h.gateway.sendCount)
        release.countDown();assertTrue(sent.await(5,TimeUnit.SECONDS))
        val plan=h.state.pendingForwards.single().plan
        assertEquals(2,plan.size);assertEquals(2,h.state.outbox.size)
        assertEquals("processing",h.state.pendingForwards.single().status)
        assertEquals("",h.state.forwardSuccessId)
        plan.forEachIndexed { index,item ->
            val accepted=item.message.copy(status=2,seq=20L+index)
            h.gateway.foundMessages[accepted.id]=accepted
            h.gateway.sendCallbacks[index](Result.success(accepted))
            if(index==0)assertEquals("",h.state.forwardSuccessId)
        }
        assertEquals("completed",h.state.pendingForwards.single().status)
        val successId=h.state.pendingForwards.single().id
        assertEquals(successId,h.state.forwardSuccessId)
        assertTrue(h.state.outbox.isEmpty())
        h.controller.consumeForwardNotice(successId,"")
        assertEquals("",h.state.forwardSuccessId)
        // 重复 SDK 回调不重复发出成功事件。
        h.gateway.sendCallbacks.last()(Result.success(plan.last().message.copy(status=2,seq=21)))
        assertEquals("",h.state.forwardSuccessId)
    }
    @Test fun conversationPreviewFallsBackToLatestMessageWhenSdkClearsIt() {
        val h=Harness();h.controller.open(conversation)
        val latest=ChatMessage("latest","列表预览不能空白",false,20,2,20,"""{"clientMsgID":"latest","contentType":101,"sendID":"peer","textElem":{"content":"列表预览不能空白"}}""")
        h.gateway.events.messages(listOf(conversation.target to latest))
        h.gateway.events.conversations(listOf(conversation.copy(preview="",latestMessage=latest)))
        assertEquals("列表预览不能空白",h.state.conversations.single().preview)
    }
    @Test fun multiRecipientVideoPreservesOnceAndTracksEachSdkIdWithoutServerBatch() {
        val h=Harness();h.controller.open(conversation);h.gateway.resolveEachPeer=true
        val preserveCalls=java.util.concurrent.atomic.AtomicInteger()
        h.controller.attachBusiness(object:ChatBusiness {
            override val baseUrl="https://service.invalid/api/v1"
            override fun request(method:String,path:String,body:JsonObject?,query:Map<String,String>):JsonElement {
                if(path.startsWith("/im/peers/"))return JsonParser.parseString("""{"canChat":true,"imUserId":"${path.substringAfterLast('/')}"}""")
                assertEquals("/forward-media/preserve",path)
                preserveCalls.incrementAndGet()
                val preserved=body!!.getAsJsonObject("sourceSnapshot").deepCopy()
                preserved.getAsJsonObject("content").addProperty("videoUrl","https://cdn.invalid/archive.mov")
                return preserved
            }
        })
        val video=ChatMessage("source-video","[视频]",true,1,2,2,"""{"clientMsgID":"source-video","contentType":104,"videoElem":{"videoUrl":"https://cdn.invalid/original.mov","videoType":"mov","videoUUID":"v1","snapshotUrl":"https://cdn.invalid/cover.jpg","snapshotUUID":"c1","duration":8,"videoSize":1024,"snapshotWidth":360,"snapshotHeight":640}}""")
        val targets=listOf("first","second","third","fourth").map { ChatForwardTarget(it,it,"contact",businessUserId=it) }
        h.controller.submitForward(listOf(video),ChatForwardSelection(targets),done={ assertTrue(it.isSuccess) })
        // 提交不等归档：4 个目标全部立即按原始 URL 发出。
        h.awaitState { it.pendingForwards.singleOrNull()?.plan?.size==4&&it.outbox.size==4&&h.gateway.sendCallbacks.size==4 }
        fun currentPlan()=h.state.pendingForwards.single().plan
        assertEquals(4,currentPlan().map { it.message.id }.distinct().size)
        currentPlan().forEach {
            val elem=JsonParser.parseString(it.message.serialized).asJsonObject.getAsJsonObject("videoElem")
            assertEquals("https://cdn.invalid/original.mov",elem["videoUrl"].asString)
            assertEquals("mov",elem["videoType"].asString)
            assertEquals("v1",elem["videoUUID"].asString)
        }
        // 归档后台收尾：每个源媒体只 preserve 一次，条目标记 archived。
        h.awaitState { preserveCalls.get()==1&&currentPlan().all { it.archived } }
        h.gateway.sendCallbacks[0](Result.success(currentPlan()[0].message.copy(status=2,seq=7)))
        h.gateway.sendCallbacks[1](Result.failure(ChatFailure(10001)))
        h.gateway.sendCallbacks[2](Result.success(currentPlan()[2].message.copy(status=2,seq=10)))
        h.gateway.sendCallbacks[3](Result.success(currentPlan()[3].message.copy(status=2,seq=11)))
        assertEquals("",h.state.forwardSuccessId)
        assertEquals(3,h.state.pendingForwards.single().plan.count { it.accepted })
        assertEquals(4,h.gateway.sendCount)
        h.gateway.events.messages(listOf(currentPlan()[1].target to currentPlan()[1].message.copy(status=2,seq=9)))
        assertEquals("completed",h.state.pendingForwards.single().status)
        assertEquals(4,h.gateway.sendCount)
    }
    private fun imageSource(id:String)=ChatMessage(id,"[图片]",true,1,2,2,"""{"clientMsgID":"$id","contentType":102,"pictureElem":{"sourcePath":"","sourcePicture":{"uuid":"p1","url":"https://cdn.invalid/original.jpg","type":"image/jpeg","width":640,"height":480,"size":1024},"bigPicture":{"uuid":"p1","url":"https://cdn.invalid/original.jpg","type":"image/jpeg","width":640,"height":480,"size":1024},"snapshotPicture":{"uuid":"p1","url":"https://cdn.invalid/original.jpg","type":"image/jpeg","width":640,"height":480,"size":1024}}}""")
    private fun archiveImageSnapshot(body:JsonObject?):JsonObject {
        val preserved=body!!.getAsJsonObject("sourceSnapshot").deepCopy().asJsonObject
        val content=preserved.getAsJsonObject("content")
        listOf("sourcePicture","bigPicture","snapshotPicture").forEach { name -> content.getAsJsonObject(name).addProperty("url","https://cdn.invalid/archive.jpg") }
        return preserved
    }
    @Test fun imageForwardSendsImmediatelyWhileArchiveRunsInBackground() {
        val h=Harness();h.controller.open(conversation)
        val entered=CountDownLatch(1);val release=CountDownLatch(1)
        h.controller.attachBusiness(object:ChatBusiness {
            override val baseUrl="https://service.invalid/api/v1"
            override fun request(method:String,path:String,body:JsonObject?,query:Map<String,String>):JsonElement {
                if(path.startsWith("/im/peers/"))return JsonParser.parseString("""{"canChat":true,"imUserId":"${path.substringAfterLast('/')}"}""")
                assertEquals("/forward-media/preserve",path)
                entered.countDown();check(release.await(5,TimeUnit.SECONDS))
                return archiveImageSnapshot(body)
            }
        })
        h.controller.submitForward(listOf(imageSource("source-image")),ChatForwardSelection(listOf(ChatForwardTarget("peer","peer","contact",businessUserId="peer"))),done={ assertTrue(it.isSuccess) })
        // 提交不等归档：preserve 被阻塞期间消息已按原始 URL 发出（转发秒完成）。
        assertTrue(entered.await(5,TimeUnit.SECONDS))
        h.awaitState { h.gateway.sendCallbacks.size==1 }
        assertEquals("https://cdn.invalid/original.jpg",JsonParser.parseString(h.state.outbox.single().message.serialized).asJsonObject.getAsJsonObject("pictureElem").getAsJsonObject("sourcePicture")["url"].asString)
        release.countDown()
        // 归档仅后台收尾：标记落盘，已发出的消息 payload 不再改动。
        h.awaitState { it.pendingForwards.singleOrNull()?.plan?.singleOrNull()?.archived==true }
        assertEquals("https://cdn.invalid/original.jpg",JsonParser.parseString(h.state.outbox.single().message.serialized).asJsonObject.getAsJsonObject("pictureElem").getAsJsonObject("sourcePicture")["url"].asString)
        val plan=h.state.pendingForwards.single().plan
        val accepted=plan[0].message.copy(status=2,seq=7)
        h.gateway.foundMessages[accepted.id]=accepted
        h.gateway.sendCallbacks[0](Result.success(accepted))
        h.awaitState { it.pendingForwards.singleOrNull()?.status=="completed" }
        assertTrue(h.state.outbox.isEmpty())
    }
    @Test fun imageForwardDegradesToOriginalUrlWhenArchiveFailsAndStillSends() {
        val h=Harness();h.controller.open(conversation)
        h.controller.attachBusiness(object:ChatBusiness {
            override val baseUrl="https://service.invalid/api/v1"
            override fun request(method:String,path:String,body:JsonObject?,query:Map<String,String>):JsonElement {
                if(path.startsWith("/im/peers/"))return JsonParser.parseString("""{"canChat":true,"imUserId":"${path.substringAfterLast('/')}"}""")
                assertEquals("/forward-media/preserve",path)
                throw IllegalStateException("archive offline")
            }
        })
        h.controller.submitForward(listOf(imageSource("source-image")),ChatForwardSelection(listOf(ChatForwardTarget("peer","peer","contact",businessUserId="peer"))),done={ assertTrue(it.isSuccess) })
        // 归档失败不阻塞发送：仍用原始 URL 发出，且归档标记为已处理（后台收尾不再重试 preserve）。
        h.awaitState { h.gateway.sendCallbacks.size==1&&it.pendingForwards.singleOrNull()?.plan?.singleOrNull()?.archived==true }
        assertEquals("https://cdn.invalid/original.jpg",JsonParser.parseString(h.state.outbox.single().message.serialized).asJsonObject.getAsJsonObject("pictureElem").getAsJsonObject("sourcePicture")["url"].asString)
        val plan=h.state.pendingForwards.single().plan
        assertTrue(plan.single().archived)
        h.gateway.sendCallbacks[0](Result.success(plan[0].message.copy(status=2,seq=8)))
        h.awaitState { it.pendingForwards.singleOrNull()?.status=="completed" }
    }
    @Test fun oneFailedImageDoesNotBlockLaterImagesInSameForwardTarget() {
        val h=Harness();h.controller.open(conversation)
        h.controller.attachBusiness(object:ChatBusiness {
            override val baseUrl="https://service.invalid/api/v1"
            override fun request(method:String,path:String,body:JsonObject?,query:Map<String,String>):JsonElement {
                if(path.startsWith("/im/peers/"))return JsonParser.parseString("""{"canChat":true,"imUserId":"${path.substringAfterLast('/')}"}""")
                assertEquals("/forward-media/preserve",path)
                return archiveImageSnapshot(body)
            }
        })
        h.controller.submitForward(listOf(imageSource("source-one"),imageSource("source-two")),ChatForwardSelection(listOf(ChatForwardTarget("peer","peer","contact",businessUserId="peer"))),done={ assertTrue(it.isSuccess) })
        h.awaitState { h.gateway.sendCallbacks.size==1 }
        h.gateway.sendCallbacks[0](Result.failure(ChatFailure(10001)))
        h.awaitState { h.gateway.sendCallbacks.size==2 }
        val second=h.state.pendingForwards.single().plan[1].message
        h.gateway.sendCallbacks[1](Result.success(second.copy(status=2,seq=9)))
        h.awaitState { it.pendingForwards.singleOrNull()?.plan?.all { entry -> entry.attempted }==true }
        assertEquals(2,h.gateway.sendCount)
        assertEquals(1,h.state.pendingForwards.single().plan.count { it.accepted })
        assertTrue(h.state.pendingForwards.single().plan.first().attempted)
    }
    @Test fun resumedUnsubmittedImageSendsImmediatelyWithoutPreserve() {
        val h=Harness()
        val owner=AccountStorage.key("https://service.invalid/api/v1","business","im")
        val store=PendingForwards(File(h.directory,"pending-forwards.json"),owner)
        val source=imageSource("source-image")
        val prepared=source.copy(id="fixed-forward-id",status=1,seq=0,serialized="""{"clientMsgID":"fixed-forward-id","contentType":102,"pictureElem":{"sourcePath":"","sourcePicture":{"url":"https://cdn.invalid/original.jpg","type":""},"snapshotPicture":{"url":"https://cdn.invalid/original.jpg","type":""}}}""")
        val job=store.put("si_test",listOf(source),ChatForwardSelection(listOf(ChatForwardTarget("peer","peer","contact",businessUserId="peer"))))
        store.update(job.id) { it.copy(status="processing",plan=listOf(PreparedForward(target,prepared,attempted=false,archived=false,sourceId=source.id))) }
        val preserveCalls=java.util.concurrent.atomic.AtomicInteger()
        h.controller.attachBusiness(object:ChatBusiness {
            override val baseUrl="https://service.invalid/api/v1"
            override fun request(method:String,path:String,body:JsonObject?,query:Map<String,String>):JsonElement {
                if(path=="/forward-media/preserve") { preserveCalls.incrementAndGet();return archiveImageSnapshot(body) }
                return JsonParser.parseString("""{"canChat":true}""")
            }
        })
        h.controller.start(AccountIdentity("business","im"),"https://service.invalid/api/v1","token","https://im.invalid","wss://im.invalid",h.root)
        h.controller.open(conversation)
        assertEquals("failed",h.state.pendingForwards.single().status)
        h.controller.forwardTaskAction(job.id,"retry") { assertTrue(it.isSuccess) }
        // 恢复路径不等归档：直接以已存 payload（原始 URL）提交。
        h.awaitState { h.gateway.sendStarted.count==1L&&h.state.outbox.isNotEmpty() }
        assertEquals(0,preserveCalls.get())
        val entry=h.state.outbox.single()
        assertEquals("fixed-forward-id",entry.id)
        assertEquals("https://cdn.invalid/original.jpg",JsonParser.parseString(entry.message.serialized).asJsonObject.getAsJsonObject("pictureElem").getAsJsonObject("sourcePicture")["url"].asString)
    }
    private fun recoverPreparedForward(foundStatus:Int?,picture:Boolean=false):Harness {
        val h=Harness()
        val owner=AccountStorage.key("https://service.invalid/api/v1","business","im")
        val store=PendingForwards(File(h.directory,"pending-forwards.json"),owner)
        val source=ChatMessage("source","hello",true,1,2,2,"""{"contentType":101,"textElem":{"content":"hello"}}""")
        val prepared=source.copy(id="fixed-forward-id",status=1,seq=0,serialized=if(picture)"""{"clientMsgID":"fixed-forward-id","contentType":102,"pictureElem":{"sourcePath":"","sourcePicture":{"url":"https://cdn.invalid/preserved.jpg","type":""},"snapshotPicture":{"url":"https://cdn.invalid/thumb.jpg","type":""}}}""" else """{"clientMsgID":"fixed-forward-id","contentType":101,"textElem":{"content":"hello"}}""")
        val job=store.put("si_test",listOf(source),ChatForwardSelection(listOf(ChatForwardTarget("peer","peer","contact",businessUserId="peer"))))
        store.update(job.id) { it.copy(status="processing",plan=listOf(PreparedForward(target,prepared,attempted=true))) }
        // 模拟 0.3.3 文档尚未包含新增诊断字段。
        val legacyFile=File(h.directory,"pending-forwards.json")
        val legacy=JsonParser.parseString(legacyFile.readText()).asJsonObject
        legacy.getAsJsonArray("entries").forEach { it.asJsonObject.remove("failureStage");it.asJsonObject.remove("failureCode") }
        legacyFile.writeText(legacy.toString())
        if(foundStatus!=null)h.gateway.foundMessages[prepared.id]=prepared.copy(status=foundStatus,seq=if(foundStatus==2)22 else 0)
        h.controller.attachBusiness(object:ChatBusiness {
            override val baseUrl="https://service.invalid/api/v1"
            override fun request(method:String,path:String,body:JsonObject?,query:Map<String,String>)=JsonParser.parseString("""{"canChat":true}""")
        })
        h.controller.start(AccountIdentity("business","im"),"https://service.invalid/api/v1","token","https://im.invalid","wss://im.invalid",h.root)
        h.controller.open(conversation)
        assertEquals("failed",h.state.pendingForwards.single().status)
        h.controller.forwardTaskAction(job.id,"retry") { assertTrue(it.isSuccess) }
        return h
    }
    @Test fun recoveredForwardWithAcceptedSdkIdNeverSendsAgain() {
        val h=recoverPreparedForward(2)
        h.awaitState { it.pendingForwards.singleOrNull()?.status=="completed" }
        assertEquals(0,h.gateway.sendCount);assertTrue(h.state.outbox.isEmpty())
    }
    @Test fun recoveredForwardWithUncertainSdkIdNeverBlindlyResends() {
        val h=recoverPreparedForward(null)
        h.awaitState { it.pendingForwards.singleOrNull()?.status=="uncertain" }
        assertEquals(0,h.gateway.sendCount);assertTrue(h.state.outbox.isEmpty())
    }
    @Test fun recoveredForwardWithExplicitSdkFailureReusesTheSameId() {
        val h=recoverPreparedForward(3)
        h.awaitState { it.outbox.singleOrNull()?.state==OutboxState.SENDING }
        assertEquals("fixed-forward-id",h.state.outbox.single().id)
        assertEquals(0,h.gateway.forwardCreates)
        assertTrue(h.gateway.sendStarted.await(5,TimeUnit.SECONDS))
        assertEquals(1,h.gateway.sendCallbacks.size)
        assertEquals(1,h.gateway.sendCount)
    }
    @Test fun recoveredFailedImageRepairsOldEmptyTypesWithoutReplacingSdkIdOrArchivedUrls() {
        val h=recoverPreparedForward(3,picture=true)
        h.awaitState { it.outbox.singleOrNull()?.state==OutboxState.SENDING }
        val sent=h.state.outbox.single().message
        assertEquals("fixed-forward-id",sent.id)
        assertEquals(0,h.gateway.forwardCreates)
        val elem=JsonParser.parseString(sent.serialized).asJsonObject.getAsJsonObject("pictureElem")
        listOf("sourcePicture","bigPicture","snapshotPicture").forEach { assertEquals("image/jpeg",elem.getAsJsonObject(it)["type"].asString) }
        assertEquals("https://cdn.invalid/preserved.jpg",elem.getAsJsonObject("sourcePicture")["url"].asString)
        assertEquals("https://cdn.invalid/thumb.jpg",elem.getAsJsonObject("snapshotPicture")["url"].asString)
    }
    @Test fun recoveredUncertainImageKeepsItsPayloadAndNeverResendsWithoutSdkEvidence() {
        val h=recoverPreparedForward(null,picture=true)
        h.awaitState { it.pendingForwards.singleOrNull()?.status=="uncertain" }
        assertEquals(0,h.gateway.sendCount)
        val job=h.state.pendingForwards.single()
        assertEquals("",JsonParser.parseString(job.plan.single().message.serialized).asJsonObject.getAsJsonObject("pictureElem").getAsJsonObject("sourcePicture")["type"].asString)
        assertEquals("",h.state.forwardSuccessId)
        assertEquals(job.id,h.state.forwardFailureId)
    }
    @Test fun failedSdkForwardRecordsCodeAndLateLocalSuccessDoesNotResend() {
        val h=recoverPreparedForward(3)
        h.awaitState { it.outbox.singleOrNull()?.state==OutboxState.SENDING }
        assertTrue(h.gateway.sendStarted.await(5,TimeUnit.SECONDS))
        h.gateway.sendDone(Result.failure(ChatFailure(1001)))
        val failed=h.state.pendingForwards.single()
        assertEquals("uncertain",failed.status)
        assertEquals("sdk",failed.failureStage);assertEquals(1001,failed.failureCode)
        assertEquals("",h.state.forwardSuccessId);assertEquals(failed.id,h.state.forwardFailureId)
        h.controller.consumeForwardNotice("",failed.id)
        val accepted=failed.plan.single().message.copy(status=2,seq=20)
        h.gateway.events.messages(listOf(target to accepted))
        assertEquals("completed",h.state.pendingForwards.single().status)
        assertEquals(failed.id,h.state.forwardSuccessId)
        assertEquals(1,h.gateway.sendCount)
    }
    @Test fun tagForwardUsesBusinessSelectorAndRequiresQueuedAcceptance() {
        val h=Harness();h.controller.open(conversation)
        var requestBody:JsonObject?=null
        val done=CountDownLatch(1)
        h.controller.attachBusiness(object:ChatBusiness {
            override val baseUrl="https://service.invalid/api/v1"
            override fun request(method:String,path:String,body:JsonObject?,query:Map<String,String>):JsonElement {
                assertEquals("/forward-batches",path);requestBody=body
                return JsonParser.parseString("{\"status\":\"queued\",\"taskIds\":[\"task\"]}")
            }
        })
        var result:Result<ChatForwardResult>?=null
        val text=ChatMessage("source","你好",true,1,2,2,"""{"contentType":101,"textElem":{"content":"你好"}}""")
        h.controller.submitForward(listOf(text),ChatForwardSelection(listOf(ChatForwardTarget("tag","朋友","tag",tagId="tag-business"))),done={ result=it;done.countDown() })
        assertTrue(done.await(5,TimeUnit.SECONDS));assertTrue(result!!.getOrThrow().queued)
        h.awaitState { it.pendingForwards.any { job -> job.remoteTaskIds==listOf("task") } }
        assertEquals("tags",requestBody!!.getAsJsonObject("selector").get("mode").asString)
        assertEquals("tag-business",requestBody!!.getAsJsonObject("selector").getAsJsonArray("tagIds").single().asString)
        assertEquals(0,h.gateway.sendCount)
    }
    private fun serverProgress(status:String="processing",success:Int=0,pending:Int=2)=JsonParser.parseString("""{"id":"task","status":"$status","sourceConversationId":"si_test","sourceClientMsgId":"source","targetCount":2,"successCount":$success,"failedCount":0,"skippedCount":0,"cancelledCount":0,"pendingCount":$pending,"processingCount":0,"sourceSnapshot":{"contentType":101,"content":{"content":"hello"}}}""").asJsonObject
    private fun queuedServerForward(response:java.util.concurrent.atomic.AtomicReference<JsonObject>,cacheFails:Boolean=false):Harness {
        val h=Harness();h.controller.open(conversation)
        h.controller.attachBusiness(object:ChatBusiness {
            override val baseUrl="https://service.invalid/api/v1"
            override fun request(method:String,path:String,body:JsonObject?,query:Map<String,String>):JsonElement {
                if(path=="/forward-batches")return JsonParser.parseString("""{"status":"queued","taskIds":["task"]}""")
                assertEquals("/forward-task-progress",path)
                return response.get().deepCopy()
            }
            override fun rememberForwardMedia(source:ChatMessage,preserved:JsonObject) { if(cacheFails)error("optional cache unavailable") }
        })
        val source=ChatMessage("source","hello",true,1,2,2,"""{"contentType":101,"textElem":{"content":"hello"}}""")
        h.controller.submitForward(listOf(source),ChatForwardSelection(listOf(ChatForwardTarget("tag","朋友","tag",tagId="tag"))),done={ assertTrue(it.getOrThrow().queued) })
        h.awaitState { it.pendingForwards.singleOrNull()?.remoteTaskIds==listOf("task") }
        return h
    }
    private fun queryLocalForward(h:Harness):ChatForwardProgress {
        val done=CountDownLatch(1);var result:Result<List<ChatForwardProgress>>?=null
        h.controller.forwardProgress(listOf(h.state.pendingForwards.single().id)) { result=it;done.countDown() }
        assertTrue(done.await(5,TimeUnit.SECONDS))
        return result!!.getOrThrow().single()
    }
    @Test fun queuedServerForwardOnlyAnnouncesSuccessAfterMatchedCompleteCountsAndIgnoresOptionalCacheFailure() {
        val response=java.util.concurrent.atomic.AtomicReference(serverProgress())
        val h=queuedServerForward(response,cacheFails=true)
        val id=h.state.pendingForwards.single().id
        assertEquals("processing",queryLocalForward(h).status)
        assertEquals("",h.state.forwardSuccessId)
        response.set(serverProgress("completed",success=2,pending=0))
        assertEquals("completed",queryLocalForward(h).status)
        assertEquals(id,h.awaitState { it.forwardSuccessId==id }.forwardSuccessId)
    }
    @Test fun mismatchedOrIncompleteServerCompletionNeverAnnouncesSuccess() {
        val invalid=listOf(
            serverProgress("completed",2,0).apply { addProperty("id","other-task") },
            serverProgress("completed",2,0).apply { addProperty("sourceConversationId","other-room") },
            serverProgress("completed",2,0).apply { addProperty("sourceClientMsgId","other-source") },
            serverProgress("completed",1,1),
            serverProgress("completed",2,1),
            serverProgress("completed",2,0).apply { remove("processingCount") },
            serverProgress("completed",2,0).apply { addProperty("successCount",1.5) }
        )
        invalid.forEach { raw ->
            val h=queuedServerForward(java.util.concurrent.atomic.AtomicReference(raw))
            assertEquals("uncertain",queryLocalForward(h).status)
            assertEquals("",h.state.forwardSuccessId)
            assertEquals("server_unconfirmed",h.state.pendingForwards.single().failureStage)
        }
    }
    @Test fun matchedServerPartialFailureReportsFailureRatherThanSuccess() {
        val raw=serverProgress("partially_completed",success=1,pending=0).apply { addProperty("failedCount",1) }
        val h=queuedServerForward(java.util.concurrent.atomic.AtomicReference(raw))
        val id=h.state.pendingForwards.single().id
        assertEquals("failed",queryLocalForward(h).status)
        assertEquals("",h.state.forwardSuccessId)
        assertEquals(id,h.awaitState { it.forwardFailureId==id }.forwardFailureId)
    }
    @Test fun forwardNoticesDistinguishSuccessPartialAndUnconfirmedResults() {
        assertEquals("转发成功",forwardNotice("completed",2,2))
        assertEquals("部分成功：已送出 2 条，1 条未送达。请查看目标会话，避免重复转发。",forwardNotice("failed",3,2))
        assertEquals("转发未送达，请检查接收对象的群状态或发言权限。",forwardNotice("failed",2,0))
        assertEquals("转发结果尚未全部确认，请稍后查看聊天记录。",forwardNotice("uncertain",0,0,uncertain=true))
    }
    @Test fun successfulMuteFlipsMessageMenuBeforeSdkMemberEvent() {
        val h=Harness(true);h.controller.open(h.gateway.peerResult)
        val sender="abcdef12123412341234123456789abc"
        val message=ChatMessage("member","你好",false,1,seq=15,serialized="""{"sendID":"$sender","contentType":101}""")
        h.gateway.member=ChatGroupMember(sender,"member",false,"成员")
        h.controller.attachBusiness(object:ChatBusiness {
            override val baseUrl="https://service.invalid/api/v1"
            override fun request(method:String,path:String,body:JsonObject?,query:Map<String,String>):JsonElement=when {
                path.startsWith("/im/groups/by-im/") -> JsonParser.parseString("""{"businessGroupId":"123456","role":"owner"}""")
                path=="/group-members/mute" -> JsonParser.parseString("""{"isMuted":true}""")
                else -> JsonParser.parseString("""{"items":[]}""")
            }
        })
        val muted=CountDownLatch(1)
        h.controller.performAction(message,ChatAction.MUTE_10_MIN) { assertTrue(it.isSuccess);muted.countDown() }
        assertTrue(muted.await(5,TimeUnit.SECONDS))
        val menuDone=CountDownLatch(1);var menu:ChatMessageMenu?=null
        h.controller.loadMessageMenu(message) { menu=it.getOrThrow();menuDone.countDown() }
        assertTrue(menuDone.await(5,TimeUnit.SECONDS));assertTrue(menu!!.muted)
    }
    @Test fun groupMenuDoesNotGrantAdministratorsAuthorityOverOtherAdmins() {
        val h=Harness(true);h.controller.open(h.gateway.peerResult)
        val sender="abcdef12123412341234123456789abc"
        val message=ChatMessage("member","你好",false,1,seq=15,serialized="""{"sendID":"$sender","contentType":101}""")
        h.gateway.member=ChatGroupMember(sender,"admin",true,"公开群昵称")
        var role="admin"
        h.controller.attachBusiness(object:ChatBusiness {
            override val baseUrl="https://service.invalid/api/v1"
            override fun request(method:String,path:String,body:JsonObject?,query:Map<String,String>):JsonElement=when {
                path.startsWith("/im/groups/by-im/") -> JsonParser.parseString("""{"businessGroupId":"123456","role":"$role"}""")
                else -> JsonParser.parseString("""{"items":[]}""")
            }
        })
        fun menu():ChatMessageMenu {
            val done=CountDownLatch(1);var result:Result<ChatMessageMenu>?=null
            h.controller.loadMessageMenu(message) { result=it;done.countDown() }
            assertTrue(done.await(5,TimeUnit.SECONDS));return result!!.getOrThrow()
        }
        val admin=menu()
        assertFalse(admin.canManage);assertFalse(admin.canRecall);assertTrue(admin.muted);assertTrue(admin.senderInGroup)
        assertEquals("公开群昵称",admin.publicName)
        role="owner"
        assertTrue(menu().canManage);assertTrue(menu().canRecall)
        h.gateway.member=ChatGroupMember(sender,"owner",false)
        assertFalse(menu().canManage)
    }
    @Test fun memberPurgeUsesBusinessEndpointAndKeepsRejoinedMessagesVisible() {
        val h=Harness(true);h.controller.open(h.gateway.peerResult)
        val sender="abcdef12123412341234123456789abc"
        val boundary=java.time.Instant.parse("2026-11-13T00:00:00Z").toEpochMilli()
        val old=ChatMessage("old","old",false,boundary-1,seq=12,serialized="""{"sendID":"$sender","contentType":101}""")
        val new=old.copy(id="new",time=boundary+1,seq=13)
        h.gateway.events.messages(listOf(h.groupTarget to old,h.groupTarget to new))
        assertEquals(2,h.state.messages.size)
        var purgeBody:JsonObject?=null
        h.controller.attachBusiness(object:ChatBusiness {
            override val baseUrl="https://service.invalid/api/v1"
            override fun request(method:String,path:String,body:JsonObject?,query:Map<String,String>):JsonElement=when {
                path.startsWith("/im/groups/by-im/") -> JsonParser.parseString("""{"businessGroupId":"123456","role":"owner"}""")
                path=="/group-members/purge-messages" -> {
                    purgeBody=body
                    JsonParser.parseString("""{"userId":"abcdef12-1234-1234-1234-123456789abc","purgedAt":"2026-11-13T00:00:00Z"}""")
                }
                else -> JsonParser.parseString("""{"items":[]}""")
            }
        })
        val done=CountDownLatch(1);var result:Result<Unit>?=null
        h.controller.performAction(old,ChatAction.PURGE) { result=it;done.countDown() }
        assertTrue(done.await(5,TimeUnit.SECONDS));assertTrue(result!!.isSuccess)
        assertEquals("123456",purgeBody!!.get("groupId").asString)
        assertEquals("abcdef12-1234-1234-1234-123456789abc",purgeBody!!.get("memberUserId").asString)
        assertEquals(listOf("new"),h.state.messages.map { it.id })
        assertEquals(0,h.gateway.clearCount)
    }
    @Test fun customStickerLoadsBusinessPagesAndDeletesOnlySelectedSticker() {
        val h=Harness()
        var requestedPage="";var deleted:JsonObject?=null
        h.controller.attachBusiness(object:ChatBusiness {
            override val baseUrl="https://service.invalid/api/v1"
            override fun request(method:String,path:String,body:JsonObject?,query:Map<String,String>):JsonElement {
                if(path=="/stickers/delete") { deleted=body;return JsonObject() }
                assertEquals("/stickers",path);assertEquals("100",query["size"]);requestedPage=query["page"].orEmpty()
                return JsonParser.parseString("""[{"id":"sticker-id","url":"https://cdn.invalid/animated.gif"}]""")
            }
        })
        val loaded=CountDownLatch(1);var page:ChatPickerPage?=null
        h.controller.loadStickers(2) { page=it.getOrThrow();loaded.countDown() }
        assertTrue(loaded.await(5,TimeUnit.SECONDS));assertEquals("2",requestedPage)
        assertTrue(page!!.end);assertEquals("https://cdn.invalid/animated.gif",page!!.items.single().content)
        val removed=CountDownLatch(1)
        h.controller.deleteSticker("sticker-id") { assertTrue(it.isSuccess);removed.countDown() }
        assertTrue(removed.await(5,TimeUnit.SECONDS))
        assertEquals(listOf("sticker-id"),deleted!!.getAsJsonArray("stickerIds").map { it.asString })
    }
    @Test fun customStickerSendsAnImageThroughDurableOutboxAndWaitsForSdkAcceptance() {
        val h=Harness();h.controller.open(conversation)
        var result:Result<ChatMessage>?=null
        h.controller.sendFavorite("image","https://cdn.invalid/animated.gif") { result=it }
        assertNull(result);assertEquals("https://cdn.invalid/animated.gif",h.gateway.remoteImageUrl)
        assertEquals(OutboxState.SENDING,h.state.outbox.single().state)
        h.gateway.sendDone(Result.success(h.gateway.created.copy(status=2,seq=12)))
        assertTrue(result!!.isSuccess);assertEquals(1,h.gateway.sendCount)
    }
    @Test fun imageAppearsAndIsDurableWhileUploadIsBlockedAndLateAccountWorkIsIgnored() {
        val h=Harness();h.controller.open(conversation)
        val local=LocalMedia(File(h.root,"draft.png").apply { writeBytes(byteArrayOf(1,2)) },"image.png","image/png",MediaKind.IMAGE,width=80,height=60)
        val started=CountDownLatch(1);val release=CountDownLatch(1)
        h.controller.attachBusiness(object:ChatBusiness {
            override val baseUrl="https://service.invalid/api/v1"
            override fun request(method:String,path:String,body:JsonObject?,query:Map<String,String>)=JsonParser.parseString("""{"canChat":true}""")
            override fun uploadMedia(media:LocalMedia):UploadedMedia { started.countDown();check(release.await(5,TimeUnit.SECONDS));return UploadedMedia(media,"https://cdn.invalid/upload.png") }
        })
        var accepted=false
        assertTrue(h.controller.sendMedia(local) { accepted=it })
        assertTrue(accepted);assertTrue(started.await(5,TimeUnit.SECONDS))
        assertEquals(1,h.state.messages.size);assertEquals(MediaUploadState.UPLOADING,h.state.mediaUploads.single().state)
        assertTrue(File(h.directory,"media-uploads.json").isFile)
        assertEquals(0,h.gateway.sendCount);assertTrue(h.state.outbox.isEmpty())
        h.deferCallbacks=true;h.controller.logout();release.countDown()
        h.deferred.poll(5,TimeUnit.SECONDS)?.invoke() ?: error("Expected late upload callback")
        assertTrue(h.state.messages.isEmpty());assertTrue(h.state.mediaUploads.isEmpty());assertEquals(0,h.gateway.sendCount)
        val restored=PendingMediaUploads(File(h.directory,"media-uploads.json"),AccountStorage.key("https://service.invalid/api/v1","business","im"))
        assertEquals(MediaUploadState.FAILED,restored.all().single().state)
    }
    @Test fun mediaDraftIsAcknowledgedOnlyAfterUploadAndDurableOutboxWrite() {
        val h=Harness();h.controller.open(conversation)
        val local=LocalMedia(File(h.root,"draft.m4a").apply { writeBytes(byteArrayOf(1,2,3)) },"语音.m4a","audio/mp4",MediaKind.VOICE,duration=2)
        val uploading=CountDownLatch(1);val releaseUpload=CountDownLatch(1);val queued=CountDownLatch(1)
        h.controller.attachBusiness(object:ChatBusiness {
            override val baseUrl="https://service.invalid/api/v1"
            override fun request(method:String,path:String,body:JsonObject?,query:Map<String,String>)=JsonParser.parseString("""{"canChat":true}""")
            override fun uploadMedia(media:LocalMedia):UploadedMedia {
                uploading.countDown();check(releaseUpload.await(5,TimeUnit.SECONDS))
                return UploadedMedia(media,"https://cdn.invalid/voice.m4a")
            }
        })
        val callbacks=java.util.concurrent.CopyOnWriteArrayList<Boolean>()
        assertTrue(h.controller.sendMedia(local) { saved ->
            callbacks+=saved
            if(saved)check(File(h.directory,"app-outbox.json").readText().contains("sdk-id"))
            queued.countDown()
        })
        assertTrue(uploading.await(5,TimeUnit.SECONDS));assertTrue(callbacks.isEmpty())
        assertTrue(h.state.outbox.isEmpty());assertEquals(0,h.gateway.sendCount)
        releaseUpload.countDown();assertTrue(queued.await(5,TimeUnit.SECONDS))
        assertEquals(listOf(true),callbacks)
        assertEquals("sdk-id",h.state.outbox.single().id)
        assertTrue(local.file.exists())
    }
    @Test fun failedUploadKeepsVoiceDraftAndReturnsFalseWithoutSending() {
        val h=Harness();h.controller.open(conversation)
        val local=LocalMedia(File(h.root,"draft.m4a").apply { writeBytes(byteArrayOf(1)) },"语音.m4a","audio/mp4",MediaKind.VOICE)
        h.controller.attachBusiness(object:ChatBusiness {
            override val baseUrl="https://service.invalid/api/v1"
            override fun request(method:String,path:String,body:JsonObject?,query:Map<String,String>)=JsonParser.parseString("""{"canChat":true}""")
            override fun uploadMedia(media:LocalMedia):UploadedMedia=error("fixture upload failed")
        })
        val queued=CountDownLatch(1);val callbacks=java.util.concurrent.CopyOnWriteArrayList<Boolean>()
        assertTrue(h.controller.sendMedia(local) { callbacks+=it;queued.countDown() })
        assertTrue(queued.await(5,TimeUnit.SECONDS));assertEquals(listOf(false),callbacks)
        assertTrue(local.file.exists());assertTrue(h.state.outbox.isEmpty());assertEquals(0,h.gateway.sendCount)
        assertFalse(h.state.uploading)
    }
    @Test fun imageQueueAcknowledgesDurableLocalTaskBeforeUploadAndRetainsItIfOutboxWriteFails() {
        val h=Harness();h.controller.open(conversation)
        val local=LocalMedia(File(h.root,"draft.jpg").apply { writeBytes(byteArrayOf(1)) },"图片.jpg","image/jpeg",MediaKind.IMAGE,width=2,height=2)
        val stored=File(h.directory,"app-outbox.json").apply { mkdirs() }
        File(stored,"preserved").writeText("do not delete")
        h.controller.attachBusiness(object:ChatBusiness {
            override val baseUrl="https://service.invalid/api/v1"
            override fun request(method:String,path:String,body:JsonObject?,query:Map<String,String>)=JsonParser.parseString("""{"canChat":true}""")
            override fun uploadMedia(media:LocalMedia)=UploadedMedia(media,"https://cdn.invalid/image.jpg")
        })
        val queued=CountDownLatch(1);val callbacks=java.util.concurrent.CopyOnWriteArrayList<Boolean>()
        assertTrue(h.controller.sendMedia(local) { callbacks+=it;queued.countDown() })
        assertTrue(queued.await(5,TimeUnit.SECONDS));assertEquals(listOf(true),callbacks)
        h.awaitState { it.mediaUploads.singleOrNull()?.state==MediaUploadState.FAILED }
        assertTrue(local.file.exists());assertTrue(h.state.outbox.isEmpty());assertEquals(0,h.gateway.sendCount)
        assertEquals("do not delete",File(stored,"preserved").readText())
    }
    @Test fun mediaRejectionCompletesDraftCallbackOnceWithoutStartingUpload() {
        val h=Harness()
        val callbacks=mutableListOf<Boolean>()
        assertFalse(h.controller.sendMedia(LocalMedia(File(h.root,"draft"),"draft","audio/mp4",MediaKind.VOICE)) { callbacks+=it })
        assertEquals(listOf(false),callbacks);assertEquals(0,h.gateway.sendCount)
    }
    @Test fun roomReadRequestsAreCoalescedWithinTheBurstWindow() {
        val h=Harness()
        h.controller.open(h.gateway.peerResult)
        val before=h.gateway.readCount
        val target=h.gateway.peerResult.target
        h.gateway.events.messages(listOf(target to ChatMessage("burst-1","a",false,100,seq=1)))
        h.gateway.events.messages(listOf(target to ChatMessage("burst-2","b",false,101,seq=2)))
        assertEquals("A burst must not issue one SDK markRead per message",before,h.gateway.readCount)
        h.controller.logout()
    }
}
