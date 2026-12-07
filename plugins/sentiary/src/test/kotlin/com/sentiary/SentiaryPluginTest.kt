package com.sentiary

import com.google.gson.JsonParser
import org.gradle.testkit.runner.GradleRunner
import org.gradle.util.GradleVersion
import org.junit.jupiter.api.Test
import org.junit.jupiter.api.io.TempDir
import org.junit.jupiter.params.ParameterizedTest
import org.junit.jupiter.params.provider.CsvSource
import org.junit.jupiter.params.provider.ValueSource
import java.io.File
import kotlin.test.assertEquals
import kotlin.test.assertTrue

class SentiaryPluginTest {
    @TempDir lateinit var directory: File

    private fun write(
        name: String,
        text: String,
    ): File =
        directory.resolve(name).apply {
            parentFile.mkdirs()
            writeText(text.trimIndent())
        }

    private fun runner(
        vararg args: String,
        gradleVersion: String = "9.1.0",
    ) = GradleRunner
        .create()
        .withGradleVersion(gradleVersion)
        .withProjectDir(directory)
        .withPluginClasspath()
        .withArguments(
            *args,
            "--stacktrace",
            "--configuration-cache",
            "--parallel",
            "--max-workers=2",
            *if (GradleVersion.version(gradleVersion) >= GradleVersion.version("8.8")) {
                arrayOf("-Dorg.gradle.unsafe.isolated-projects=true")
            } else {
                emptyArray()
            },
        )

    private fun cli(): File =
        write(
            "cli.py",
            """
        #!/usr/bin/env python3
        import json,sys,pathlib,hashlib
        root=pathlib.Path(__file__).parent
        if sys.argv[1]=='version':
            print(json.dumps({'version':'test','integrationProtocols':[1]}))
        else:
            with (root/'pulls.log').open('a') as f: f.write('offline\n' if '--offline' in sys.argv else 'online\n')
            files=[]
            if '--integration-request' in sys.argv:
                request=json.loads(pathlib.Path(sys.argv[sys.argv.index('--integration-request')+1]).read_text())
                assert set(request)=={'bindings'}
                for binding in request['bindings']:
                    path=pathlib.Path(binding['resourceRoot'])/'values'/'strings.xml'
                    path.parent.mkdir(parents=True,exist_ok=True)
                    content=('<resources><string name="remote">'+binding["output"]+'</string></resources>').encode()
                    path.write_bytes(content)
                    files.append({'output':binding['output'],'path':str(path),'sha256':hashlib.sha256(content).hexdigest()})
            print(json.dumps({'files':files}))
    """,
        ).apply { setExecutable(true) }

    @ParameterizedTest
    @ValueSource(strings = ["8.0", "8.14.5", "9.1.0"])
    fun `generic task needs no frameworks and runs again with configuration reuse`(gradleVersion: String) {
        val cli = cli()
        write(
            "settings.gradle.kts",
            """
            plugins { id("com.sentiary.gradle") }
            rootProject.name = "generic"
        """,
        )
        write("build.gradle.kts", "")
        write(
            "gradle.properties",
            "sentiary.cliExecutable=${cli.absolutePath}\norg.jetbrains.compose.hot.reload.disable=true\nkotlin.internal.collectFUSMetrics=false",
        )
        // Configuration alone must not execute the CLI or read a missing config.
        runner("help", gradleVersion = gradleVersion).build()
        assertTrue(!directory.resolve("pulls.log").exists())
        runner("sentiaryPull", gradleVersion = gradleVersion).build()
        val repeated = runner("sentiaryPull", gradleVersion = gradleVersion).build()
        assertTrue(repeated.output.contains("Reusing configuration cache"), repeated.output)
        assertEquals(listOf("online", "online"), directory.resolve("pulls.log").readLines())
        runner("sentiaryPull", "--offline", gradleVersion = gradleVersion).build()
        assertEquals("offline", directory.resolve("pulls.log").readLines().last())
    }

    @Test fun `project credentials use the Gradle user home fallback`() {
        credentialFixture()
        val properties = write("test-kit/gradle.properties", "sentiary.credentials.FIXTURE_MOBILE_KEY=fixture-property-key")

        val result = runner("sentiaryPull")
            .withTestKitDir(properties.parentFile)
            .withEnvironment(credentialEnvironment())
            .build()

        assertEquals("property", receivedCredential())
        assertTrue(!result.output.contains("fixture-property-key"))
    }

    @ParameterizedTest
    @ValueSource(strings = ["fixture-process-key", ""])
    fun `process environment takes precedence over a Gradle credential`(value: String) {
        credentialFixture()
        directory.resolve("gradle.properties").appendText("\nsentiary.credentials.FIXTURE_MOBILE_KEY=fixture-property-key\n")

        runner("sentiaryPull")
            .withEnvironment(credentialEnvironment() + ("FIXTURE_MOBILE_KEY" to value))
            .build()

        assertEquals(if (value.isEmpty()) "empty" else "process", receivedCredential())
    }

    @ParameterizedTest
    @ValueSource(strings = ["8.0", "9.1.0"])
    fun `changed project credential reference is used with configuration cache reuse`(gradleVersion: String) {
        credentialFixture()
        val properties = write(
            "test-kit/gradle.properties",
            """
            sentiary.credentials.FIXTURE_MOBILE_KEY=fixture-property-key
            sentiary.credentials.FIXTURE_ROTATED_KEY=fixture-rotated-key
            """,
        )
        fun pull() =
            runner("sentiaryPull", gradleVersion = gradleVersion)
                .withTestKitDir(properties.parentFile)
                .withEnvironment(credentialEnvironment())
                .build()

        pull()
        assertEquals("property", receivedCredential())
        val config = directory.resolve("config/mobile.toml")
        config.writeText(config.readText().replace("FIXTURE_MOBILE_KEY", "FIXTURE_ROTATED_KEY"))
        val repeated = pull()

        assertTrue(repeated.output.contains("Reusing configuration cache"), repeated.output)
        assertEquals("rotated", receivedCredential())
        assertTrue(!repeated.output.contains("fixture-rotated-key"))
    }

    @Test fun `offline pull does not load Gradle credentials`() {
        credentialFixture()
        directory.resolve("gradle.properties").appendText("\nsentiary.credentials.FIXTURE_MOBILE_KEY=fixture-property-key\n")

        runner("sentiaryPull", "--offline").withEnvironment(credentialEnvironment()).build()

        assertEquals("missing", receivedCredential())
    }

    private fun credentialEnvironment() =
        System.getenv() - listOf("FIXTURE_MOBILE_KEY", "FIXTURE_ROTATED_KEY", "FIXTURE_UNREFERENCED_KEY")

    private fun receivedCredential() = directory.resolve("credential-source.txt").readText()

    private fun credentialFixture() {
        val cli = write(
            "credential-cli.py",
            """
            #!/usr/bin/env python3
            import os,pathlib,sys
            sources={None:'missing','':'empty','fixture-property-key':'property',
                     'fixture-process-key':'process','fixture-rotated-key':'rotated'}
            assert os.getenv('FIXTURE_UNREFERENCED_KEY') is None
            assert all(value is None or value == '' or value not in arg for value in sources for arg in sys.argv)
            mobile=os.getenv('FIXTURE_MOBILE_KEY')
            rotated=os.getenv('FIXTURE_ROTATED_KEY')
            assert mobile is None or rotated is None
            if sys.argv[1]=='version':
                assert mobile in (None, '', 'fixture-process-key') and rotated is None
                print('{"version":"test","integrationProtocols":[1]}')
            else:
                pathlib.Path('credential-source.txt').write_text(sources[rotated if rotated is not None else mobile])
                print('{"files":[]}')
            """,
        ).apply { setExecutable(true) }
        write("settings.gradle.kts", "plugins { id(\"com.sentiary.gradle\") }")
        write(
            "gradle.properties",
            """
            sentiary.cliExecutable=${cli.absolutePath}
            sentiary.config=config/mobile.toml
            sentiary.credentials.FIXTURE_UNREFERENCED_KEY=fixture-unreferenced-key
            """,
        )
        write(
            "config/mobile.toml",
            """
            [projects."mobile.app"]
            api_key = {
                env = 'FIXTURE_MOBILE_KEY',
            }
            """,
        )
    }

    @Test fun `incompatible override fails clearly`() {
        val cli = write(
            "incompatible.sh",
            """
            #!/bin/sh
            echo '{"version":"old","integrationProtocols":[2]}'
        """,
        ).apply { setExecutable(true) }
        write("settings.gradle.kts", "plugins { id(\"com.sentiary.gradle\") }")
        write(
            "gradle.properties",
            "sentiary.cliExecutable=${cli.absolutePath}\norg.jetbrains.compose.hot.reload.disable=true\nkotlin.internal.collectFUSMetrics=false",
        )
        val result = runner("sentiaryPull").buildAndFail()
        assertTrue(result.output.contains("does not support integration protocol 1"), result.output)
    }

    @ParameterizedTest
    @CsvSource("8.0, 2.0.21, 1.7.3", "8.14.5, 2.3.20, 1.10.3", "9.1.0, 2.3.20, 1.10.3")
    fun `compose KMP stages conventional and explicit resources with one shared pull`(
        gradleVersion: String,
        kotlinVersion: String,
        composeVersion: String,
    ) {
        composeFixture(kotlinVersion = kotlinVersion, composeVersion = composeVersion)
        val tasks = arrayOf(":one:prepareComposeResourcesTaskForCommonMain", ":two:prepareComposeResourcesTaskForCommonMain")
        val result = runner(*tasks, gradleVersion = gradleVersion).build()
        assertTrue(result.output.contains(":sentiaryPull"), result.output)
        val repeated = runner(*tasks, gradleVersion = gradleVersion).build()
        assertTrue(repeated.output.contains("Reusing configuration cache"), repeated.output)
        assertEquals(listOf("online", "online"), directory.resolve("pulls.log").readLines())
        val staged = directory.resolve("one/build/sentiary/staging/compose/commonMain")
        assertTrue(staged.resolve("values/strings.xml").isFile)
        assertEquals("local", staged.resolve("files/local.txt").readText())
        assertEquals("extra", staged.resolve("files/extra.txt").readText())
        directory.resolve("generated").deleteRecursively()
        runner(*tasks, "--offline", gradleVersion = gradleVersion).build()
        assertTrue(directory.resolve("generated/one/values/strings.xml").isFile)
        assertEquals("offline", directory.resolve("pulls.log").readLines().last())
    }

    @Test fun `compose rejects distinct physical inputs at the same relative path`() {
        composeFixture()
        write("extra/one/values/strings.xml", "<resources/>")
        val result = runner(":one:prepareComposeResourcesTaskForCommonMain").buildAndFail()
        assertTrue(result.output.contains("Resource collision at values/strings.xml"), result.output)
    }

    @ParameterizedTest
    @CsvSource("8.14.5, 8.13.2", "9.1.0, 9.0.0")
    fun `android app and library preserve resource layer priority with direct tasks`(
        gradleVersion: String,
        androidPluginVersion: String,
    ) {
        androidFixture(androidPluginVersion)
        val tasks = arrayOf(":app:mergeFreeDebugResources", ":library:packageDebugResources")
        runner(*tasks, gradleVersion = gradleVersion).build()
        val repeated = runner(*tasks, gradleVersion = gradleVersion).build()
        assertTrue(repeated.output.contains("Reusing configuration cache"), repeated.output)
        assertEquals(listOf("online", "online"), directory.resolve("pulls.log").readLines())
        for (layer in listOf("main", "debug", "free", "freeDebug")) {
            val staged = directory.resolve("app/build/sentiary/staging/android/$layer/values/strings.xml")
            assertTrue(staged.readText().contains("app$layer"))
        }
        val merged = directory
            .resolve("app/build/intermediates")
            .walkTopDown()
            .filter { it.isFile && it.name == "values.xml" && it.path.contains("merged.dir") }
            .toList()
        assertTrue(merged.any { it.readText().contains(">appfreeDebug</string>") }, "Variant source set must win: $merged")
        assertEquals(
            "<resources><string name=\"local\">Local</string></resources>",
            directory.resolve("app/build/sentiary/staging/android/main/values/local.xml").readText(),
        )
    }

    @Test fun `android local collision fails without replacing previous staging`() {
        androidFixture()
        write("app/src/main/res/values/strings.xml", "<resources/>")
        val result = runner(":app:mergeFreeDebugResources").buildAndFail()
        assertTrue(result.output.contains("Resource collision at values/strings.xml"), result.output)
    }

    @Test
    fun `unknown Android production source set fails clearly`() {
        androidFixture()
        val settings = directory.resolve("settings.gradle.kts")
        settings.writeText(settings.readText().replace("sourceSet=\"main\"", "sourceSet=\"missing\""))
        val result = runner("help").buildAndFail()
        assertTrue(result.output.contains("does not belong to an enabled production variant"), result.output)
    }

    @Test
    fun `unknown Compose source set fails clearly`() {
        composeFixture()
        val settings = directory.resolve("settings.gradle.kts")
        settings.writeText(settings.readText().replace("sourceSet=\"commonMain\"", "sourceSet=\"missing\""))
        val result = runner("help").buildAndFail()
        assertTrue(result.output.contains("Unknown Compose source set missing"), result.output)
    }

    private fun androidFixture(androidPluginVersion: String = "9.0.0") {
        val cli = cli()
        write(
            "local.properties",
            "sdk.dir=" +
                (
                    System.getenv("ANDROID_HOME") ?: System.getenv("ANDROID_SDK_ROOT")
                        ?: (System.getProperty("user.home") + "/Library/Android/sdk")
                    ),
        )
        write(
            "gradle.properties",
            "sentiary.cliExecutable=${cli.absolutePath}\nandroid.useAndroidX=true\nkotlin.internal.collectFUSMetrics=false",
        )
        val bindings = listOf("main", "debug", "free", "freeDebug").joinToString("\n") { layer ->
            "create(\"$layer\") { modulePath=\":app\"; output=\"app$layer\"; sourceSet=\"$layer\"; resourceRoot=\"generated/app$layer\" }"
        }
        write(
            "settings.gradle.kts",
            """
            pluginManagement { repositories { google(); mavenCentral(); gradlePluginPortal() } }
            plugins { id("com.sentiary.gradle") }
            dependencyResolutionManagement { repositories { google(); mavenCentral() } }
            rootProject.name = "android-test"
            include(":app", ":library")
            sentiary { android {
                $bindings
                create("library") { modulePath=":library"; output="library"; sourceSet="main"; resourceRoot="generated/library" }
            } }
        """,
        )
        write(
            "build.gradle.kts",
            """
            plugins {
                id("com.android.application") version "$androidPluginVersion" apply false
                id("com.android.library") version "$androidPluginVersion" apply false
                id("org.jetbrains.kotlin.android") version "2.3.20" apply false
            }
        """,
        )
        write(
            "app/build.gradle.kts",
            """
            plugins { id("com.android.application") }
            android {
                namespace="test.app"; compileSdk=36
                defaultConfig { minSdk=23; targetSdk=36 }
                flavorDimensions += "tier"
                productFlavors { create("free") { dimension="tier" }; create("paid") { dimension="tier" } }
            }
        """,
        )
        write(
            "library/build.gradle.kts",
            """
            plugins { id("com.android.library") }
            android { namespace="test.library"; compileSdk=36; defaultConfig { minSdk=23 } }
        """,
        )
        write(
            "app/src/main/AndroidManifest.xml",
            "<manifest xmlns:android=\"http://schemas.android.com/apk/res/android\"><application/></manifest>",
        )
        write("library/src/main/AndroidManifest.xml", "<manifest/>")
        write("app/src/main/res/values/local.xml", "<resources><string name=\"local\">Local</string></resources>")
    }

    @Test fun `real CLI verifies online again after reuse and restores resources offline`() {
        realCliResources(resourceOptions = false)
    }

    @Test fun `real CLI stages selected plurals unchanged with configuration cache and offline restoration`() {
        realCliResources(resourceOptions = true)
    }

    @Test fun `real CLI resolves global project credentials after configuration cache reuse`() {
        realCliResources(resourceOptions = false, credentialMode = "global")
    }

    @Test fun `real CLI resolves separate project references after configuration cache reuse`() {
        realCliResources(resourceOptions = false, credentialMode = "references")
    }

    private fun realCliResources(
        resourceOptions: Boolean,
        credentialMode: String = "inline",
    ) {
        val executable = File(System.getProperty("sentiary.test.cli", ""))
        org.junit.jupiter.api.Assumptions
            .assumeTrue(executable.isFile, "Set SENTIARY_TEST_CLI to a protocol 1 CLI binary")
        composeFixture(executable)
        write("keys.txt", "remote\ntruck_count\n")
        write("required.txt", "truck_count\n")
        write("plurals.txt", "truck_count\n")
        val options = if (resourceOptions) {
            """
            keys_file = "keys.txt"
            required_keys_file = "required.txt"
            plural_bases_file = "plurals.txt"
            """.trimIndent()
        } else {
            ""
        }
        val projectCredential = if (credentialMode == "references") {
            "api_key = { env = \"FIXTURE_MOBILE_KEY\" }"
        } else if (credentialMode == "global") {
            "api_key = \" \""
        } else {
            "api_key = \"fixture-key\""
        }
        val secondProject = if (credentialMode == "references") {
            """
            [projects.second]
            id = "fixture-second"
            api_key = { env = "FIXTURE_SECOND_KEY" }
            languages = ["en"]
            """.trimIndent()
        } else {
            ""
        }
        val secondAlias = if (credentialMode == "references") "second" else "app"
        write(
            "sentiary.toml",
            """
            config_version = 1
            [projects.app]
            id = "fixture"
            $projectCredential
            languages = ["en"]
            $secondProject
            [outputs.one]
            project = "app"
            format = "compose"
            path = "generated/one/values/strings.xml"
            $options
            [outputs.two]
            project = "$secondAlias"
            format = "compose"
            path = "generated/two/values/strings.xml"
            $options
            [outputs.unbound]
            project = "app"
            format = "json"
            path = "unbound/{language}.json"
        """,
        )
        val stateRequests = java.util.concurrent.atomic
            .AtomicInteger()
        val exportRequests = java.util.concurrent.atomic
            .AtomicInteger()
        val expectedKey = java.util.concurrent.atomic
            .AtomicReference(if (credentialMode == "inline") "fixture-key" else "fixture-environment-secret")
        val server = com.sun.net.httpserver.HttpServer
            .create(java.net.InetSocketAddress("127.0.0.1", 0), 0)
        server.createContext("/") { exchange ->
            val key = if (exchange.requestURI.path.contains("fixture-second")) {
                "fixture-second-secret"
            } else {
                expectedKey.get()
            }
            assertTrue(exchange.requestHeaders.getFirst("Authorization") == "Bearer $key", "Incorrect project authorization")
            if (exchange.requestURI.path.endsWith("/info")) {
                stateRequests.incrementAndGet()
                val bytes = """
                    {"termsLastModified":"2026-01-01T00:00:00.123456Z","languages":["en"]}
                """.trimIndent()
                    .toByteArray()
                exchange.sendResponseHeaders(200, bytes.size.toLong())
                exchange.responseBody.use { it.write(bytes) }
            } else {
                assertEquals("POST", exchange.requestMethod)
                assertTrue(exchange.requestURI.path.endsWith("/export"))
                val request = exchange.requestBody.use { it.readBytes().decodeToString() }
                assertTrue(!request.contains("capability"), request)
                if (resourceOptions) {
                    assertTrue(request.contains("\"pluralBases\":[\"truck_count\"]"), request)
                }
                exportRequests.incrementAndGet()
                val plural = if (resourceOptions) {
                    "<plurals name=\"truck_count\"><item quantity=\"one\">One truck</item><item quantity=\"other\">%1\$d trucks</item></plurals>"
                } else {
                    ""
                }
                val files = JsonParser.parseString(request).asJsonObject.getAsJsonArray("files")
                val ids = files.map { it.asJsonObject.get("id").asString }
                assertTrue(ids.isNotEmpty())
                val bytes = buildString {
                    ids.forEach { id ->
                        append("--fixture\r\n")
                        append("Content-Disposition: form-data; name=\"$id\"; filename=\"strings.xml\"\r\n")
                        append("Content-Type: application/xml\r\n\r\n")
                        append("<resources><string name=\"remote\">Actual CLI</string>$plural</resources>\r\n")
                    }
                    append("--fixture\r\nContent-Disposition: form-data; name=\"manifest\"\r\n\r\n")
                    append("""{"successes":[${ids.joinToString { "\"$it\"" }}],"errors":{}}""")
                    append("\r\n--fixture--\r\n")
                }.toByteArray()
                exchange.responseHeaders.set("Content-Type", "multipart/form-data; boundary=fixture")
                exchange.sendResponseHeaders(200, bytes.size.toLong())
                exchange.responseBody.use { it.write(bytes) }
            }
        }
        server.start()
        val environment =
            System.getenv() +
                mapOf(
                    "SENTIARY_USER_API_KEY" to "",
                    "SENTIARY_PROJECT_API_KEY" to if (credentialMode == "global") "fixture-environment-secret" else "",
                    "FIXTURE_MOBILE_KEY" to "fixture-environment-secret",
                    "FIXTURE_SECOND_KEY" to "fixture-second-secret",
                    "SENTIARY_BASE_URL" to "http://127.0.0.1:${server.address.port}",
                    "SENTIARY_CACHE_DIR" to directory.resolve("cache").path,
                )
        val tasks = arrayOf(":one:prepareComposeResourcesTaskForCommonMain", ":two:prepareComposeResourcesTaskForCommonMain")
        val projectCount = if (credentialMode == "references") 2 else 1
        try {
            val first = runner(*tasks).withEnvironment(environment).build()
            assertEquals(1, first.tasks.count { it.path == ":sentiaryPull" })
            assertEquals(projectCount, stateRequests.get())
            assertEquals(projectCount, exportRequests.get())
            val repeatedEnvironment = if (credentialMode == "inline") {
                environment
            } else {
                expectedKey.set("rotated-fixture-secret")
                val variable = if (credentialMode == "global") "SENTIARY_PROJECT_API_KEY" else "FIXTURE_MOBILE_KEY"
                environment + (variable to "rotated-fixture-secret")
            }
            val repeated = runner(*tasks).withEnvironment(repeatedEnvironment).build()
            assertTrue(repeated.output.contains("Reusing configuration cache"), repeated.output)
            assertEquals(projectCount * 2, stateRequests.get())
            assertEquals(projectCount, exportRequests.get())
            assertTrue(!first.output.contains("fixture-environment-secret"))
            assertTrue(!repeated.output.contains("rotated-fixture-secret"))
            directory.resolve(".gradle/configuration-cache").walkTopDown().filter(File::isFile).forEach { file ->
                val state = file.readBytes().toString(Charsets.ISO_8859_1)
                assertTrue(!state.contains("fixture-environment-secret"))
                assertTrue(!state.contains("fixture-second-secret"))
                assertTrue(!state.contains("rotated-fixture-secret"))
            }
            assertTrue(!directory.resolve("unbound").exists())
            directory.resolve("generated").deleteRecursively()
            server.stop(0)
            val offlineEnvironment = environment + mapOf(
                "SENTIARY_PROJECT_API_KEY" to "offline-conflict-secret",
                "SENTIARY_USER_API_KEY" to "offline-conflict-user-secret",
                "FIXTURE_MOBILE_KEY" to "",
                "FIXTURE_SECOND_KEY" to "",
            )
            runner(*tasks, "--offline").withEnvironment(offlineEnvironment).build()
            assertTrue(directory.resolve("generated/one/values/strings.xml").readText().contains("Actual CLI"))
            assertTrue(directory.resolve("generated/two/values/strings.xml").isFile)
            if (resourceOptions) {
                val generated = directory.resolve("generated/one/values/strings.xml").readText()
                assertTrue(generated.contains("<plurals name=\"truck_count\">"))
                assertTrue(generated.contains("%1\$d trucks"))
                write("keys.txt", "remote\n")
                val failed = runner(*tasks, "--offline").withEnvironment(environment).buildAndFail()
                assertTrue(failed.output.contains("no completed download set"), failed.output)
                assertEquals(generated, directory.resolve("generated/one/values/strings.xml").readText())
            }
        } finally {
            server.stop(0)
        }
    }

    private fun composeFixture(
        cli: File = cli(),
        kotlinVersion: String = "2.3.20",
        composeVersion: String = "1.10.3",
    ) {
        write(
            "gradle.properties",
            "sentiary.cliExecutable=${cli.absolutePath}\norg.jetbrains.compose.hot.reload.disable=true\nkotlin.internal.collectFUSMetrics=false",
        )
        write(
            "settings.gradle.kts",
            """
            pluginManagement { repositories { gradlePluginPortal(); mavenCentral(); google() } }
            plugins { id("com.sentiary.gradle") }
            rootProject.name = "compose-test"
            include(":one", ":two")
            extensions.configure<com.sentiary.SentiaryExtension> {
                compose {
                    create("one") { modulePath=":one"; output="one"; sourceSet="commonMain"; resourceRoot="generated/one"; localDirectories=listOf("extra/one") }
                    create("two") { modulePath=":two"; output="two"; sourceSet="commonMain"; resourceRoot="generated/two" }
                }
            }
        """,
        )
        write(
            "build.gradle.kts",
            """
            plugins {
                kotlin("multiplatform") version "$kotlinVersion" apply false
                id("org.jetbrains.kotlin.plugin.compose") version "$kotlinVersion" apply false
                id("org.jetbrains.compose") version "$composeVersion" apply false
            }
        """,
        )
        for (module in listOf("one", "two")) {
            write(
                "$module/build.gradle.kts",
                """
                plugins { kotlin("multiplatform"); id("org.jetbrains.compose"); id("org.jetbrains.kotlin.plugin.compose") }
                repositories { mavenCentral(); google() }
                kotlin { jvm() }
            """,
            )
        }
        write("one/src/commonMain/composeResources/files/local.txt", "local")
        write("extra/one/files/extra.txt", "extra")
    }
}
