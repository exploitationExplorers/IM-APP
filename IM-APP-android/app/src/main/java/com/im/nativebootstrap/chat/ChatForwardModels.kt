package com.im.nativebootstrap.chat

data class ChatForwardTarget(
    val id:String,val name:String,val kind:String,val avatar:String="",
    val businessUserId:String="",val businessGroupId:String="",val imGroupId:String="",val tagId:String="",
)
data class ChatForwardPage(val items:List<ChatForwardTarget>,val nextCursor:String="",val nextOffset:Int=0,val end:Boolean=true,val total:Int=0)
data class ChatForwardSelection(val targets:List<ChatForwardTarget>,val allFriends:Boolean=false,val excludedUserIds:Set<String> = emptySet())
data class ChatForwardResult(val queued:Boolean,val messages:Int,val targets:Int,val taskIds:List<String> = emptyList())
data class ChatForwardProgress(val id:String,val status:String,val total:Int,val success:Int,val failed:Int,val pending:Int)

/** 与服务端任务、SDK 直发共用的最终提示；部分成功必须给出成功/未送达数量，避免用户重复转发。 */
internal fun forwardNotice(status:String,total:Int,success:Int,uncertain:Boolean=false):String {
    if(status=="processing"||status=="queued")return ""
    if(uncertain)return if(success>0)"部分成功：已送出 $success 条，其余结果待确认，请查看目标会话。" else "转发结果尚未全部确认，请稍后查看聊天记录。"
    if(total<=0)return if(status=="completed")"转发成功" else "转发未送达，请检查接收对象的群状态或发言权限。"
    if(status=="completed"&&success==total)return "转发成功"
    if(success>0)return "部分成功：已送出 $success 条，${total-success} 条未送达。请查看目标会话，避免重复转发。"
    return "转发未送达，请检查接收对象的群状态或发言权限。"
}
