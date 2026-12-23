plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}

val appIdProperty = providers.gradleProperty("applicationId").orElse("org.tugantry.app").get()
val appVersionCode = providers.gradleProperty("versionCode").orElse("1").get().toInt()
val appVersionName = providers.gradleProperty("versionName").orElse("0.1.0").get()

android {
    namespace = "org.tugantry.app"
    compileSdk = 36

    defaultConfig {
        applicationId = appIdProperty
        minSdk = 29
        targetSdk = 36
        versionCode = appVersionCode
        versionName = appVersionName
    }

    buildTypes {
        debug {
            applicationIdSuffix = ".debug"
            versionNameSuffix = "-debug"
        }
        release {
            isMinifyEnabled = true
            isShrinkResources = true
            proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"))
            // Release APKs are signed outside Gradle; credentials never enter its cache.
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    buildFeatures {
        buildConfig = true
    }
    lint {
        abortOnError = true
        checkReleaseBuilds = true
        warningsAsErrors = true
    }
}

kotlin {
    compilerOptions {
        jvmTarget.set(org.jetbrains.kotlin.gradle.dsl.JvmTarget.JVM_17)
    }
}

dependencies {
    implementation("androidx.activity:activity:1.13.1")
    // Core 1.19.1 requires compileSdk 37 / AGP 9.1; keep the SDK 36 compatible release.
    //noinspection GradleDependency
    implementation("androidx.core:core:1.18.0")
    testImplementation("junit:junit:4.13.2")
}
