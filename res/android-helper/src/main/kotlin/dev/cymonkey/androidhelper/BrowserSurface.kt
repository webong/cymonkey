package dev.cymonkey.androidhelper

import android.webkit.CookieManager
import android.webkit.WebView
import androidx.webkit.WebViewCompat
import io.github.webong.ext.web.android.AttachedWebView
import org.json.JSONObject
import java.lang.ref.WeakReference

/** A browser surface explicitly registered by its owning app. Calls run on the UI thread. */
interface BrowserSurface {
    val currentUrl: String?
    val pageTitle: String?
    fun evaluateApprovedScript(source: String, completion: (Boolean) -> Unit)
    fun cookieHeader(): String?
}

fun interface DocumentScriptHandle { fun remove() }

/** Optional per-frame injection, available only on WebViews with DOCUMENT_START_SCRIPT support. */
interface FrameScriptSurface : BrowserSurface {
    val supportsFrameScripts: Boolean
    fun addFrameScript(source: String, allowedOriginRules: Set<String>): DocumentScriptHandle
}

class WebViewSurface(webView: WebView, cookieManager: CookieManager? = null) : FrameScriptSurface, AutoCloseable {
    private val reference = WeakReference(webView)
    private val attachment = AttachedWebView(webView, "cymonkey-android", cookieManager)

    override val currentUrl: String? get() = reference.get()?.url
    override val pageTitle: String? get() = reference.get()?.title
    override val supportsFrameScripts: Boolean
        get() = reference.get() != null && attachment.supportsDocumentStartScripts()

    override fun addFrameScript(source: String, allowedOriginRules: Set<String>): DocumentScriptHandle {
        val view = reference.get() ?: throw IllegalStateException("WebView is unavailable")
        check(supportsFrameScripts) { "this WebView does not support document-start script registration" }
        val handler = WebViewCompat.addDocumentStartJavaScript(view, source, allowedOriginRules)
        return DocumentScriptHandle { handler.remove() }
    }

    override fun evaluateApprovedScript(source: String, completion: (Boolean) -> Unit) {
        if (reference.get() == null) {
            completion(false)
            return
        }
        try {
            // Ext rejects stale navigation and failed evaluations. A false
            // Cymonkey page guard must also count as a failed application.
            attachment.inject("if ((0, eval)(${JSONObject.quote(source)}) !== true) { throw new Error('page changed'); }", completion)
        } catch (_: RuntimeException) {
            completion(false)
        }
    }

    override fun cookieHeader(): String? {
        val url = currentUrl ?: return null
        return try { attachment.cookieHeader(url) }
        catch (_: RuntimeException) { null }
    }

    fun invalidateNavigation() = attachment.invalidateNavigation()

    override fun close() = attachment.close()
}
