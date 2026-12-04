# Publishing the CLI and Gradle plugin

Use this guide to validate and publish CLI assets and the Gradle settings plugin.
See the [Gradle guide](../gradle/index.md) for consumer setup.

## Versions, Configuration Cache, and Isolated Projects

Build and publish with the checked-in Gradle 8.14.5 wrapper and JDK 17. The wrapper produces an artifact for Gradle 8.0 and newer. The plugin targets Kotlin 1.8 so Gradle 8.0 can read its Kotlin DSL metadata.

Consumer tests cover Gradle 8.0, 8.14.5, and 9.1.0. The Android fixtures pair Gradle 8.14.5 with AGP 8.13.2 and Gradle 9.1.0 with AGP 9.0.0. Both use compile SDK 36. The Compose fixtures use Kotlin 2.0.21 and Compose Multiplatform 1.7.3 on Gradle 8.0, and Kotlin 2.3.20 and Compose Multiplatform 1.10.3 on Gradle 8.14.5 and 9.1.0.

The test fixtures request Configuration Cache and parallel execution. On Gradle 8.8 and newer, the plugin uses an isolated lifecycle action and the fixtures enable Isolated Projects (`-Dorg.gradle.unsafe.isolated-projects=true`).

For Isolated Projects with the matrix Compose version, set `org.jetbrains.compose.hot.reload.disable=true`. The fixtures also set `kotlin.internal.collectFUSMetrics=false` to avoid a Kotlin statistics build-service classloader conflict. Use the [canonical evaluation properties](../examples/gradle-evaluation.properties) as a starting point and replace its executable placeholder.

## Publication checklist

1. Run Go tests/vet, plugin integration tests/lint/validation, and strict documentation builds.
2. Deploy and verify the backend POST export contract, in staging, including authenticated batch info and reuse on an unchanged pull. Coordinate the production cutover with CLI and plugin availability.
3. For a CLI release, push the tag `vX.Y.Z` to publish CLI assets. For a plugin-only release, use the existing pinned CLI release.
4. Verify the published binaries, their version, and `SHA256SUMS`.
5. Publish the plugin separately using `./plugins/gradlew -p plugins :sentiary:publishPlugins`.
   Supply Gradle Plugin Portal credentials through the normal local/CI secret configuration.
6. Verify plugin marker and implementation coordinates and the pinned CLI version.
7. Verify production documentation describes the published behavior and versions.

## Monorepo development

Follow the [development guide](development.md) to build the CLI and run the plugin integration checks.

To exercise the source in a Gradle 8.14.5 consumer, include the plugin build in `settings.gradle.kts`:

```kotlin
pluginManagement {
    includeBuild("../sentiary-tools/plugins")
    repositories { gradlePluginPortal(); google(); mavenCentral() }
}
plugins { id("com.sentiary.gradle") }
```

The implementation coordinates are `com.sentiary:sentiary:2.3.1`.
The plugin marker is `com.sentiary.gradle:com.sentiary.gradle.gradle.plugin:2.3.1`
and references that implementation. From the repository root, generate both POMs
locally without publishing:

```sh
./plugins/gradlew -p plugins :sentiary:generatePomFileForPluginMavenPublication :sentiary:generatePomFileForSentiaryPluginMarkerMavenPublication
```
