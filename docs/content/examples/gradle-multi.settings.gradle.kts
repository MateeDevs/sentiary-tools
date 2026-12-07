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
rootProject.name = "sentiary-multi-example"
include(":app", ":library")

extensions.configure<com.sentiary.SentiaryExtension> {
    android {
        create("appMain") {
            modulePath = ":app"
            output = "app_main"
            sourceSet = "main"
            resourceRoot = "app/build/generated/sentiary/main"
        }
        create("appDebug") {
            modulePath = ":app"
            output = "app_debug"
            sourceSet = "debug"
            resourceRoot = "app/build/generated/sentiary/debug"
        }
        create("libraryMain") {
            modulePath = ":library"
            output = "library_main"
            sourceSet = "main"
            resourceRoot = "library/build/generated/sentiary/main"
        }
    }
}
