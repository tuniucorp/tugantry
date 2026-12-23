# AGENTS.md (android/)

- Kotlin + Android System WebView + AndroidX Activity/Core; pinned Gradle 8.14.6 (`gradle-wrapper.properties` with `distributionSha256Sum`), AGP 8.13.2, Kotlin 2.2.21, `compileSdk` / `targetSdk` 36, `minSdk` 29, Java 17 bytecode.
- Verification command: `cd android && ./gradlew --no-daemon testDebugUnitTest lintRelease assembleRelease`.
- Do not bypass HTTPS or blindly ignore SSL errors; untrusted/self-signed cluster support must require explicit user confirmation of the exact leaf certificate SHA-256 fingerprint and pin solely to the configured workspace host.
- Do not embed internal domains, hardcoded bundle IDs owned by third parties, or release keystore secrets into Git or APKs.
