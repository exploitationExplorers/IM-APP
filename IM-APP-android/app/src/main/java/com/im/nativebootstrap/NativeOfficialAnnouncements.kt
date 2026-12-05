package com.im.nativebootstrap

import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.draw.clip
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.compose.LifecycleResumeEffect
import com.google.gson.Gson
import com.google.gson.JsonObject
import com.im.nativebootstrap.business.NativePullRefresh
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.time.OffsetDateTime
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.time.format.DateTimeParseException

internal const val OFFICIAL_CHANNEL = "易可聊官方公告"
private const val OFFICIAL_ENDPOINT = "/official-announcements"
private val announcementDate = DateTimeFormatter.ofPattern("yyyy/MM/dd HH:mm")

internal data class OfficialNotice(val id: Long, val title: String, val body: String, val publishedAt: String) {
    private fun publishedDate(): OffsetDateTime? = try {
        OffsetDateTime.parse(publishedAt)
    } catch (_: DateTimeParseException) {
        null
    }

    fun timestamp(): Long? = publishedDate()?.toInstant()?.toEpochMilli()
    fun dateLabel(): String = publishedDate()?.atZoneSameInstant(ZoneId.systemDefault())?.format(announcementDate).orEmpty()
    fun cardTime(): String {
        val zoned = publishedDate()?.atZoneSameInstant(ZoneId.systemDefault()) ?: return ""
        val pattern = if (zoned.year == java.time.LocalDate.now().year) "M月d日 HH:mm" else "yyyy年M月d日 HH:mm"
        return zoned.format(DateTimeFormatter.ofPattern(pattern))
    }
}

internal data class OfficialNoticePage(val items: List<OfficialNotice>, val nextBeforeId: Long, val unread: Int, val pinned: Boolean = false)

internal suspend fun loadOfficialNotices(
    model: BootstrapViewModel, sessionTag: Long, before: Long = 0, limit: Int = 20
): OfficialNoticePage = withContext(Dispatchers.IO) {
    val data = model.businessRequest(
        "GET", OFFICIAL_ENDPOINT, query = mapOf("beforeId" to before.toString(), "limit" to limit.toString()),
        expectedOperation = sessionTag
    )
    Gson().fromJson(data, OfficialNoticePage::class.java)
}

@Composable
internal fun OfficialAnnouncementRow(item: OfficialNotice?, unread: Int, s: UniScale, open: () -> Unit) {
    val time = remember(item?.publishedAt) { item?.dateLabel().orEmpty() }
    Row(Modifier.fillMaxWidth().background(C.card).clickable(onClick = open).padding(horizontal = s.dp(40), vertical = s.dp(24)),
        verticalAlignment = Alignment.CenterVertically) {
        Image(painterResource(R.drawable.uni_logo), null, Modifier.size(s.dp(96)).clip(RoundedCornerShape(14.dp)))
        Column(Modifier.weight(1f).padding(start = s.dp(24))) {
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
                Text(OFFICIAL_CHANNEL, Modifier.weight(1f), color = C.text, fontSize = s.text(32), fontWeight = FontWeight.SemiBold)
                Text(time, color = C.faint, fontSize = s.text(22))
            }
            Row(Modifier.fillMaxWidth().padding(top = s.dp(8)), verticalAlignment = Alignment.CenterVertically) {
                Text(item?.title ?: "暂无公告", Modifier.weight(1f), color = C.hint, fontSize = s.text(26), maxLines = 1, overflow = TextOverflow.Ellipsis)
                if (unread > 0) NativeUnreadBadge(unread, s)
            }
        }
    }
}

@Composable
internal fun OfficialAnnouncementsScreen(model: BootstrapViewModel, sessionTag: Long, close: () -> Unit) {
    val scope = rememberCoroutineScope()
    var announcements by remember { mutableStateOf(emptyList<OfficialNotice>()) }
    var next by remember { mutableLongStateOf(0) }
    var loading by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf("") }
    var retry by remember { mutableLongStateOf(0) }

    fun load(before: Long = 0) {
        if (loading) return
        loading = true
        error = ""
        retry = before
        scope.launch {
            try {
                val page = loadOfficialNotices(model, sessionTag, before)
                announcements = if (before == 0L) page.items else announcements + page.items
                next = page.nextBeforeId
                val latest = page.items.firstOrNull()
                if (before == 0L && page.unread > 0 && latest != null) {
                    try {
                        val payload = JsonObject().apply { addProperty("throughId", latest.id) }
                        withContext(Dispatchers.IO) {
                            model.businessRequest("POST", "$OFFICIAL_ENDPOINT/read", payload, expectedOperation = sessionTag)
                        }
                    } catch (e: CancellationException) {
                        throw e
                    } catch (_: Exception) {
                        error = "更新已读状态失败，点击重试"
                    }
                }
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) {
                error = "公告加载失败，点击重试"
            } finally {
                loading = false
            }
        }
    }

    LifecycleResumeEffect(sessionTag) {
        load()
        onPauseOrDispose {}
    }
    Column(Modifier.fillMaxSize().background(C.page).statusBarsPadding().navigationBarsPadding()) {
        Row(Modifier.fillMaxWidth().background(C.card).height(56.dp), verticalAlignment = Alignment.CenterVertically) {
            TextButton(onClick = close) { Text("返回", color = C.primaryText) }
            Text(OFFICIAL_CHANNEL, color = C.text, fontSize = 18.sp, fontWeight = FontWeight.SemiBold)
        }
        NativePullRefresh(loading, { load() }, Modifier.weight(1f)) {
            LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(horizontal = 12.dp, vertical = 8.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                items(announcements, key = OfficialNotice::id) { announcement ->
                    val date = remember(announcement.publishedAt) { announcement.cardTime() }
                    Column(Modifier.fillMaxWidth().padding(bottom = 8.dp)) {
                        if (date.isNotEmpty()) Text(date, Modifier.align(Alignment.CenterHorizontally).clip(RoundedCornerShape(11.dp)).background(if (AppTheme.dark) Color(0xFF252933) else Color(0xFFD8DBE2)).padding(horizontal = 8.dp, vertical = 2.dp), color = C.hint, fontSize = 11.sp)
                        Row(Modifier.fillMaxWidth().padding(top = 8.dp), verticalAlignment = Alignment.Top) {
                            Image(painterResource(R.drawable.uni_logo), null, Modifier.size(36.dp).clip(RoundedCornerShape(8.dp)))
                            Column(Modifier.padding(start = 8.dp).widthIn(max = 280.dp).background(C.bubble, RoundedCornerShape(8.dp)).padding(horizontal = 12.dp, vertical = 10.dp)) {
                                Text(announcement.title.ifBlank { "公告" }, color = C.text, fontSize = 16.sp, fontWeight = FontWeight.SemiBold)
                                if (announcement.body.isNotBlank()) Text(announcement.body, Modifier.padding(top = 6.dp), color = C.text, fontSize = 15.sp, lineHeight = 22.sp)
                            }
                        }
                    }
                }
                item {
                    when {
                        error.isNotEmpty() -> TextButton(onClick = { load(retry) }) { Text(error, color = C.primaryText) }
                        loading -> Text("加载中…", color = C.hint)
                        next > 0 -> TextButton(onClick = { load(next) }) { Text("查看更早的公告", color = C.primaryText) }
                        announcements.isEmpty() -> Text("暂无公告", color = C.hint)
                    }
                }
            }
        }
    }
}
