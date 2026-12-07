package com.sentiary

import org.tomlj.Toml
import org.tomlj.TomlTable
import org.tomlj.TomlVersion
import java.io.IOException
import java.nio.file.Files
import java.nio.file.Path

private val environmentName = Regex("[A-Za-z_][A-Za-z0-9_]*")

internal fun projectCredentialEnvironmentVariables(
    buildRoot: Path,
    configPath: String,
): Set<String> {
    val config = if (configPath.isNotBlank()) {
        buildRoot.resolve(configPath).normalize()
    } else {
        generateSequence(buildRoot) { it.parent }
            .map { it.resolve("sentiary.toml") }
            .firstOrNull { !Files.notExists(it) }
            ?: return emptySet()
    }

    // The pinned CLI validates the config and reports errors without exposing its contents.
    val document = try {
        Toml.parse(config, TomlVersion.V1_1_0)
    } catch (_: IOException) {
        return emptySet()
    }
    if (document.hasErrors()) return emptySet()

    val projects = document.get("projects") as? TomlTable ?: return emptySet()
    return projects.entrySet().mapNotNullTo(mutableSetOf()) { (_, declaration) ->
        val project = declaration as? TomlTable ?: return@mapNotNullTo null
        val apiKey = project.get("api_key") as? TomlTable ?: return@mapNotNullTo null
        val name = apiKey.get("env") as? String ?: return@mapNotNullTo null
        name.takeIf { apiKey.size() == 1 && environmentName.matches(it) }
    }
}
