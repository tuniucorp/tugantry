package org.tugantry.app

import android.view.View
import androidx.core.graphics.Insets
import androidx.core.view.ViewCompat
import androidx.core.view.WindowInsetsCompat

/** Native padding owns these areas; the WebView must receive explicit zero updates. */
internal object WebViewInsets {
    fun install(root: View, resizeForKeyboard: Boolean) {
        ViewCompat.setOnApplyWindowInsetsListener(root) { view, windowInsets ->
            apply(view, windowInsets, resizeForKeyboard)
        }
        ViewCompat.requestApplyInsets(root)
    }

    fun apply(view: View, windowInsets: WindowInsetsCompat, resizeForKeyboard: Boolean): WindowInsetsCompat {
        val bars = WindowInsetsCompat.Type.systemBars() or WindowInsetsCompat.Type.displayCutout()
        val system = windowInsets.getInsets(bars)
        val keyboard = if (resizeForKeyboard) windowInsets.getInsets(WindowInsetsCompat.Type.ime()).bottom else 0
        view.setPadding(system.left, system.top, system.right, maxOf(system.bottom, keyboard))
        val handled = bars or if (resizeForKeyboard) WindowInsetsCompat.Type.ime() else 0
        // Keep dispatching zero values: CONSUMED would prevent keyboard-hide/reset notifications.
        return WindowInsetsCompat.Builder(windowInsets)
            .setInsets(handled, Insets.NONE)
            .setInsetsIgnoringVisibility(bars, Insets.NONE)
            .setDisplayCutout(null)
            .build()
    }
}
