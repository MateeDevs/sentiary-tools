import org.jetbrains.kotlin.gradle.dsl.KotlinVersion

plugins {
    `java-gradle-plugin`
    `kotlin-dsl`
    id("org.jlleitschuh.gradle.ktlint") version "13.1.0"
    alias(libs.plugins.pluginPublish)
}

dependencies {
    implementation(libs.gson)
    implementation(libs.tomlj)
    testImplementation(kotlin("test"))
    testImplementation(gradleTestKit())
    testImplementation(libs.junit)
    testRuntimeOnly(libs.junit.platform.launcher)
}

tasks.withType<Test> {
    useJUnitPlatform()
    systemProperty("sentiary.test.cli", providers.environmentVariable("SENTIARY_TEST_CLI").getOrElse(""))
}

kotlin {
    compilerOptions {
        // Gradle 8.0's Kotlin DSL needs Kotlin 1.8 metadata.
        languageVersion.set(KotlinVersion.KOTLIN_1_8)
        apiVersion.set(KotlinVersion.KOTLIN_1_8)
    }
    jvmToolchain(
        libs.versions.java
            .get()
            .toInt(),
    )
}

gradlePlugin {
    website.set("https://github.com/MateeDevs/sentiary-tools")
    vcsUrl.set("https://github.com/MateeDevs/sentiary-tools.git")
    plugins {
        create("sentiary") {
            id = "com.sentiary.gradle"
            implementationClass = "com.sentiary.SentiaryPlugin"
            version = project.version as String
            displayName = "Sentiary Gradle Plugin"
            description = "A Gradle plugin to download and manage localization files from the Sentiary platform."
            tags.set(listOf("sentiary", "strings", "localization", "translations"))
        }
    }
}
