package org.tugantry.app

import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class EngineSupportTest {
    @Test fun oldOrUnknownEngineCannotSilentlyProduceABlankWorkspace() {
        assertFalse(EngineSupport.supports("Mozilla/5.0 Version/4.0 Chrome/110.0.0.0 Mobile Safari/537.36"))
        assertFalse(EngineSupport.supports("Unknown provider TuGantry-Android/0.1.0"))
        assertFalse(EngineSupport.supports("Chrome/999999999999999999999"))
    }

    @Test fun supportedAndroidEngineKeepsWorkingWithAppUserAgentSuffix() {
        assertTrue(EngineSupport.supports("Mozilla/5.0 (Linux; Android 10; wv) Version/4.0 Chrome/111.0.0.0 Mobile Safari/537.36 TuGantry-Android/0.1.0"))
        assertTrue(EngineSupport.supports("Chrome/140.0.0.0 TuGantry-Android/0.1.0"))
    }
}
