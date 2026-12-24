plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}

android {
    namespace = "com.vapralan.receiver"
    compileSdk = 35

    defaultConfig {
        applicationId = "com.vapralan.receiver"
        minSdk = 26
        targetSdk = 35
        versionCode = 1
        versionName = "0.1.0"
    }

    buildTypes {
        release {
            isMinifyEnabled = false
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    kotlinOptions {
        jvmTarget = "17"
    }
}

dependencies {
    implementation("androidx.appcompat:appcompat:1.7.0")
    implementation("com.journeyapps:zxing-android-embedded:4.3.0")
    implementation("com.google.zxing:core:3.5.3")
    testImplementation("junit:junit:4.13.2")
    testImplementation("org.json:json:20240303")
}

// Explicit JVM benchmark. It is not part of testDebugUnitTest and does not
// measure MediaStore or a real phone.
tasks.register<JavaExec>("receiveBenchmark") {
    dependsOn("compileDebugUnitTestKotlin")
    classpath = tasks.named<Test>("testDebugUnitTest").get().classpath
    mainClass.set("com.vapralan.receiver.ReceiveBenchmark")
    val out = providers.gradleProperty("benchOut").orElse(rootProject.file("../docs/perf-baseline-android.json").absolutePath)
    val phase = providers.gradleProperty("benchPhase").orElse("baseline")
    args(out.get())
    environment("VAPRA_BENCH_PHASE", phase.get())
    maxHeapSize = "512m"
}
