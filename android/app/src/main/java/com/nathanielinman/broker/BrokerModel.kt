package com.nathanielinman.broker

import android.app.Application
import androidx.lifecycle.AndroidViewModel
import androidx.lifecycle.viewModelScope
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import org.json.JSONObject
import java.io.IOException
import java.net.URLEncoder
import java.util.Base64

/** How a request ended, in broker's words. */
data class Outcome(val text: String, val bad: Boolean)

/** Where an enrollment is. */
enum class EnrollStep { Connecting, Credential, Prf, Pc, Done }

/** Where a request is on this phone. */
enum class Phase { Request, Key, Unlocking, Denying, Done }

sealed interface Screen {
    data object Loading : Screen

    /** Not enrolled: scan the QR code `broker phone enroll` prints. */
    data class Setup(val error: String? = null) : Screen

    data class Enrolling(
        val step: EnrollStep,
        val error: String? = null,
        val notifications: Boolean = false,
        val note: String? = null,
    ) : Screen

    /** Nothing to approve, or the PC cannot be reached ([problem]). */
    data class Idle(val note: String? = null, val problem: Boolean = false) : Screen

    data class Asking(
        /** Names the request on the PC; every answer carries it. */
        val id: String,
        val request: Request,
        val phase: Phase = Phase.Request,
        val picked: Long = request.forSecs,
        val error: String? = null,
        val status: Outcome? = null,
        val outcome: Outcome? = null,
        /** Broker granted what this phone approved, as opposed to an answer from elsewhere. */
        val approved: Boolean = false,
    ) : Screen
}

/**
 * The screen once request [id], [r], arrives. A poll from the start sees the
 * open request again, which keeps what the human has done with it so far;
 * another request starts fresh, with nothing of the one before.
 */
fun Screen.showing(id: String, r: Request): Screen =
    if (this is Screen.Asking && this.id == id && phase != Phase.Done) copy(request = r) else Screen.Asking(id, r)

/**
 * Whether a key answer asked for on request [id] may still be sent: the
 * screen must have shown that request, waiting on the key, all along.
 */
fun Screen.stillWaits(id: String): Boolean = this is Screen.Asking && this.id == id && phase == Phase.Key

/**
 * The screen once broker says a request is over with [o]. Only a grant
 * that follows this phone's own unlock counts as approved here.
 */
fun Screen.finished(o: Outcome): Screen =
    if (this is Screen.Asking) copy(phase = Phase.Done, outcome = o, approved = phase == Phase.Unlocking && !o.bad)
    else Screen.Idle(o.text, o.bad)

/** Whether the app should close itself on [this] screen, with auto close [on]. */
fun Screen.closesItself(on: Boolean): Boolean =
    on && this is Screen.Asking && phase == Phase.Done && approved

/** The phone's key as the PC knows it, from each poll. */
private data class KeyInfo(val rpId: String, val credential: ByteArray, val salt: ByteArray)

class BrokerModel(app: Application) : AndroidViewModel(app) {
    private val ctx get() = getApplication<Application>()

    private val _screen = MutableStateFlow<Screen>(Screen.Loading)
    val screen: StateFlow<Screen> = _screen

    private val _autoClose = MutableStateFlow(Store.autoClose(app))
    val autoClose: StateFlow<Boolean> = _autoClose

    /** The activity's key reader, while there is an activity. */
    var reader: KeyReader? = null

    private var api: Api? = null
    private var key: KeyInfo? = null
    private var watching: Job? = null
    private var working: Job? = null
    private var foreground = false

    /** Whether [working] is reading the key, and has sent nothing yet. */
    private var waitingOnKey = false

    init {
        viewModelScope.launch {
            Events.pushed.collect {
                val s = _screen.value
                if (s is Screen.Idle || s is Screen.Asking && s.phase == Phase.Done) refresh()
            }
        }
        // An open request waits on the key straight away: touching it is
        // the approval, so there is no button to press first.
        viewModelScope.launch {
            _screen.collect {
                // Once a request is over the key must not be read for it.
                if (it is Screen.Asking && it.phase == Phase.Done && waitingOnKey) working?.cancel()
                listen()
            }
        }
    }

    // ------------------------------------------------------------ requests

    /** Asks the PC what is pending. */
    fun refresh() {
        if (working?.isActive == true && _screen.value is Screen.Enrolling) return
        val e = Store.enrollment(ctx)
        if (e == null) {
            if (_screen.value !is Screen.Setup) _screen.value = Screen.Setup()
            return
        }
        val a = Api(e.origin, e.token)
        api = a
        watch(a)
    }

    /** Refreshes when coming back to an app that has nothing open, and waits on the key again. */
    fun resumed() {
        foreground = true
        listen()
        when (val s = _screen.value) {
            is Screen.Idle, Screen.Loading -> refresh()
            is Screen.Asking -> if (s.phase == Phase.Done) refresh()
            else -> {}
        }
    }

    /**
     * Stops waiting on the key while the app is in the background, where
     * Android won't hand it NFC tags anyway; [resumed] starts again. Not on
     * pause: Android's USB permission dialog pauses the app mid-wait.
     */
    fun stopped() {
        foreground = false
        if ((_screen.value as? Screen.Asking)?.phase == Phase.Key) working?.cancel()
    }

    /**
     * Waits on the key for an open request, unless a try just failed:
     * that waits for Try again, so a key that keeps failing (plugged in,
     * say) doesn't fail over and over.
     */
    private fun listen() {
        val s = _screen.value
        if (foreground && s is Screen.Asking && s.phase == Phase.Request && s.error == null && working?.isActive != true) approve()
    }

    private fun watch(a: Api) {
        watching?.cancel()
        watching = viewModelScope.launch {
            if (_screen.value !is Screen.Asking) _screen.value = Screen.Loading
            var next = 0
            // The request this watch is about, from the first poll on.
            var id = ""
            while (isActive) {
                val data = try {
                    val about = if (id.isEmpty()) "" else "&id=${query(id)}"
                    withContext(Dispatchers.IO) { a.get("/api/poll?after=$next$about", readTimeoutMs = 35_000) }
                } catch (e: CancellationException) {
                    throw e
                } catch (e: ApiError) {
                    if (e.status == 401) {
                        _screen.value = Screen.Setup("This phone is no longer enrolled with the PC. Run broker phone enroll there and scan again.")
                    } else {
                        ended(e.message, problem = true)
                    }
                    return@launch
                } catch (e: Unreachable) {
                    ended(e.message, problem = e.cause !is java.net.ConnectException)
                    return@launch
                } catch (e: IOException) {
                    ended("Lost the PC (${e.message}).", problem = true)
                    return@launch
                }
                val now = data.optString("id")
                if (now.isEmpty()) {
                    ended("broker on the PC is older than this app. Update it there.", problem = true)
                    return@launch
                }
                if (id.isEmpty()) id = now
                val over = now != id
                if (!over) {
                    val rpId = data.optString("rpId")
                    if (!a.owns(rpId)) {
                        ended("The PC asked for a key that isn't its own ($rpId).", problem = true)
                        return@launch
                    }
                    key = runCatching {
                        KeyInfo(rpId, b64d(data.getString("credential")), b64d(data.getString("salt")))
                    }.getOrNull()
                    data.optJSONArray("messages").objects().forEach { receive(id, it) }
                    next = data.optInt("next", next)
                }
                val s = _screen.value
                if ((over || data.optBoolean("closed")) && !(s is Screen.Asking && s.phase == Phase.Done)) {
                    if (s is Screen.Asking) {
                        _screen.value = s.copy(phase = Phase.Done, outcome = s.outcome ?: Outcome("This request is over", true))
                    } else {
                        _screen.value = Screen.Idle()
                    }
                }
                val shown = _screen.value
                if (shown is Screen.Asking && shown.phase == Phase.Done) {
                    Notifications.clearRequest(ctx)
                    return@launch
                }
            }
        }
    }

    /** The PC stopped answering: a request it had is over, or there was none. */
    private fun ended(note: String?, problem: Boolean) {
        val s = _screen.value
        _screen.value = when {
            s is Screen.Asking && s.phase != Phase.Done ->
                s.copy(phase = Phase.Done, outcome = s.outcome ?: Outcome("This request is over", true))
            s is Screen.Asking -> s
            problem -> Screen.Idle(note, problem = true)
            else -> Screen.Idle()
        }
    }

    private fun receive(id: String, m: JSONObject) {
        when (m.optString("type")) {
            "request" -> {
                val r = Request.parse(m.optJSONObject("request") ?: return)
                val before = _screen.value
                if (before is Screen.Asking && before.id != id && waitingOnKey) working?.cancel()
                _screen.update { s -> s.showing(id, r) }
            }
            // The window's own steps (touch the key on the PC) mean nothing
            // here; only what follows this phone's answer is shown.
            "status" -> _screen.update { s ->
                if (s is Screen.Asking && s.phase == Phase.Unlocking) s.copy(status = Outcome(m.optString("text"), m.optBoolean("error"))) else s
            }
            "done" -> _screen.update { s -> s.finished(Outcome(m.optString("text"), m.optBoolean("error"))) }
        }
    }

    fun pick(secs: Long) {
        // It goes to the PC with the key's answer, never on its own.
        _screen.update { s -> if (s is Screen.Asking) s.copy(picked = secs) else s }
    }

    fun deny() {
        val id = (_screen.value as? Screen.Asking)?.id ?: return
        // Denying stops the wait on the key; its cancellation sees Denying and leaves it.
        _screen.update { s -> if (s is Screen.Asking) s.copy(phase = Phase.Denying, error = null) else s }
        working?.cancel()
        val a = api ?: return
        viewModelScope.launch(Dispatchers.IO) { runCatching { a.deny(id) } }
    }

    /** Waits for the key, asks it for its PRF output (a touch) and sends that to the PC. */
    fun approve() {
        val s = _screen.value as? Screen.Asking ?: return
        val k = key ?: return
        val a = api ?: return
        val r = reader ?: return
        _screen.value = s.copy(phase = Phase.Key, error = null)
        waitingOnKey = true
        working = viewModelScope.launch {
            try {
                val prf = r.use { session, state -> Fido.prf(session, k.rpId, k.credential, k.salt, state) }
                try {
                    // The request may have ended, or another taken its
                    // place, between the touch and here.
                    val now = _screen.value
                    if (!now.stillWaits(s.id)) return@launch
                    waitingOnKey = false
                    _screen.update { cur -> if (cur.stillWaits(s.id)) (cur as Screen.Asking).copy(phase = Phase.Unlocking, status = null) else cur }
                    val picked = (now as Screen.Asking).picked
                    withContext(Dispatchers.IO) {
                        a.post("/api/unlock", JSONObject().put("id", s.id).put("prf", b64e(prf)).put("for", picked))
                    }
                } finally {
                    prf.fill(0)
                }
            } catch (e: CancellationException) {
                _screen.update { cur -> if (cur.stillWaits(s.id)) (cur as Screen.Asking).copy(phase = Phase.Request) else cur }
                throw e
            } catch (e: Throwable) {
                val msg = if (e is ApiError || e is Unreachable) e.message else Fido.explain(e)
                _screen.update { cur ->
                    if (cur is Screen.Asking && cur.id == s.id && cur.phase != Phase.Done) cur.copy(phase = Phase.Request, error = msg) else cur
                }
            }
        }
    }

    fun setAutoClose(on: Boolean) {
        Store.setAutoClose(ctx, on)
        _autoClose.value = on
    }

    // ---------------------------------------------------------- enrollment

    fun setupError(message: String?) {
        _screen.value = Screen.Setup(message)
    }

    /** Enrolls with the link from `broker phone enroll`'s QR code. */
    fun enroll(link: String) {
        val parsed = Api.parseEnrollLink(link)
        if (parsed == null) {
            _screen.value = Screen.Setup("That isn't a broker enroll link. On the PC, run broker phone enroll and scan the QR code it prints.")
            return
        }
        val r = reader ?: return
        val (origin, token) = parsed
        watching?.cancel()
        working?.cancel()
        waitingOnKey = false
        working = viewModelScope.launch {
            var step = EnrollStep.Connecting
            fun at(s: EnrollStep) {
                step = s
                _screen.value = Screen.Enrolling(s)
            }
            try {
                at(EnrollStep.Connecting)
                val enroll = Api(origin, token)
                val opts = withContext(Dispatchers.IO) { enroll.get("/api/enroll") }
                val rpId = opts.getString("rpId")
                if (!enroll.owns(rpId)) throw KeyError("The PC asked for a key that isn't its own ($rpId).")
                val userId = b64d(opts.getString("userId"))
                val salt = b64d(opts.getString("salt"))
                val fcm = opts.optJSONObject("fcm")?.let {
                    FcmSettings(it.getString("project_id"), it.getString("sender_id"), it.getString("app_id"), it.getString("api_key"))
                }
                var note: String? = null
                val fcmToken = if (fcm == null) {
                    note = "The PC has no Firebase project set up (broker phone fcm), so requests won't notify this phone."
                    null
                } else {
                    runCatching { Push.token(ctx, fcm) }.getOrElse {
                        note = "Couldn't set up notifications: ${it.message}"
                        null
                    }
                }

                at(EnrollStep.Credential)
                val (credential, prf) = r.use { session, state ->
                    val c = Fido.makeCredential(session, rpId, userId, state)
                    step = EnrollStep.Prf
                    _screen.value = Screen.Enrolling(EnrollStep.Prf)
                    c to Fido.prf(session, rpId, c, salt, state)
                }

                at(EnrollStep.Pc)
                val body = JSONObject()
                    .put("credential", b64e(credential))
                    .put("prf", b64e(prf))
                    .put("app", true)
                if (fcmToken != null) body.put("fcm", fcmToken)
                val res = try {
                    withContext(Dispatchers.IO) { enroll.post("/api/enroll", body) }
                } finally {
                    prf.fill(0)
                }
                val phoneToken = res.getString("token")
                // The phone's part is half of enrolling: the PC still has
                // to unlock the vault and wrap it to this key. Only then is
                // the token worth keeping.
                val pc = Api(origin, phoneToken)
                while (isActive) {
                    val result = withContext(Dispatchers.IO) { pc.get("/api/enroll/result", readTimeoutMs = 35_000) }
                    if (!result.optBoolean("done")) continue
                    val err = result.optString("error")
                    if (err.isNotEmpty()) throw ApiError(0, err)
                    break
                }
                Store.enrolled(ctx, Enrollment(origin, phoneToken), fcm, fcmToken)
                _screen.value = Screen.Enrolling(EnrollStep.Done, notifications = fcmToken != null, note = note)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Throwable) {
                val msg = when (e) {
                    is ApiError, is Unreachable -> e.message
                    is IOException -> if (step == EnrollStep.Credential || step == EnrollStep.Prf) Fido.explain(e) else "Lost the PC (${e.message})."
                    else -> Fido.explain(e)
                }
                _screen.value = Screen.Enrolling(step, error = msg)
            }
        }
    }

    /** Leaves a finished or failed enrollment. */
    fun enrollDone() {
        working?.cancel()
        if (Store.enrollment(ctx) == null) _screen.value = Screen.Setup() else refresh()
    }

    /** Forgets the PC; enrolling again starts over. */
    fun forget() {
        watching?.cancel()
        working?.cancel()
        Store.forget(ctx)
        Notifications.clearRequest(ctx)
        _screen.value = Screen.Setup()
    }

    companion object {
        private val enc = Base64.getUrlEncoder().withoutPadding()
        private val dec = Base64.getUrlDecoder()
        fun query(s: String): String = URLEncoder.encode(s, "UTF-8")
        fun b64e(b: ByteArray): String = enc.encodeToString(b)
        fun b64d(s: String): ByteArray = dec.decode(s)
    }
}
