pluginManagement {
    repositories {
        google()
        mavenCentral()
        gradlePluginPortal()
    }
}
plugins {
    id("com.sentiary.gradle") version "2.3.2"
}
rootProject.name = "sentiary-mobile-example"
include(":android:app", ":shared")

extensions.configure<com.sentiary.SentiaryExtension> {
    android {
        create("app") {
            modulePath = ":android:app"
            output = "android"
            sourceSet = "main"
            resourceRoot = "android/app/build/generated/sentiary"
        }
    }
    compose {
        create("shared") {
            modulePath = ":shared"
            output = "compose"
            sourceSet = "commonMain"
            resourceRoot = "shared/build/generated/sentiary/composeResources"
        }
    }
}
