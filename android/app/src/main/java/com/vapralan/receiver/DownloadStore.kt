package com.vapralan.receiver

import android.content.ContentValues
import android.content.Context
import android.media.MediaScannerConnection
import android.net.Uri
import android.os.Build
import android.os.Environment
import android.provider.MediaStore
import java.io.File
import java.io.IOException

data class PublishResult(val savedName: String, val savedPath: String, val uri: Uri? = null)

class PublishFailure(val code: String, message: String) : Exception(message)

/** Downloads/VapraLan publisher. Uses IS_PENDING MediaStore on 29+ and legacy public dir on 26-28. */
class DownloadStore(private val context: Context) {
    private val relativeDir = Environment.DIRECTORY_DOWNLOADS + "/VapraLan/"

    fun publish(temp: File, desiredName: String): PublishResult {
        val safe = Pairing.sanitizeFileName(desiredName) ?: throw PublishFailure("INVALID_NAME", "手机端拒绝不安全的文件名")
        return if (Build.VERSION.SDK_INT >= 29) publishModern(temp, safe) else publishLegacy(temp, safe)
    }

    private fun existingNamesModern(): Set<String> {
        val names = HashSet<String>()
        val resolver = context.contentResolver
        val selection = MediaStore.MediaColumns.RELATIVE_PATH + "=?"
        val args = arrayOf(relativeDir)
        val projection = arrayOf(MediaStore.MediaColumns.DISPLAY_NAME)
        try {
            resolver.query(MediaStore.Downloads.EXTERNAL_CONTENT_URI, projection, selection, args, null)?.use { c ->
                while (c.moveToNext()) {
                    c.getString(0)?.let { names.add(it) }
                }
            }
        } catch (_: Exception) {
            // If a vendor query fails we still insert; MediaStore's own naming is the fallback.
        }
        return names
    }

    private fun publishModern(temp: File, desiredName: String): PublishResult {
        val resolver = context.contentResolver
        val name = Pairing.uniqueName(desiredName, existingNamesModern())
        val values = ContentValues().apply {
            put(MediaStore.MediaColumns.DISPLAY_NAME, name)
            put(MediaStore.MediaColumns.MIME_TYPE, "application/octet-stream")
            put(MediaStore.MediaColumns.RELATIVE_PATH, relativeDir)
            put(MediaStore.MediaColumns.IS_PENDING, 1)
        }
        val uri = resolver.insert(MediaStore.Downloads.EXTERNAL_CONTENT_URI, values)
            ?: throw PublishFailure("STORAGE_FAILED", "MediaStore 无法创建 Downloads 条目")
        try {
            resolver.openOutputStream(uri, "w")?.use { out ->
                temp.inputStream().use { input -> input.copyTo(out, 1 shl 20) }
            } ?: throw IOException("MediaStore output stream unavailable")
            val done = ContentValues().apply { put(MediaStore.MediaColumns.IS_PENDING, 0) }
            if (resolver.update(uri, done, null, null) <= 0) throw IOException("MediaStore publish update failed")
        } catch (e: Exception) {
            try { resolver.delete(uri, null, null) } catch (_: Exception) {}
            if (e is PublishFailure) throw e
            throw PublishFailure("STORAGE_FAILED", "手机保存失败：" + (e.message ?: "存储错误"))
        }
        val path = Environment.getExternalStoragePublicDirectory(Environment.DIRECTORY_DOWNLOADS).absolutePath + "/VapraLan/" + name
        return PublishResult(name, path, uri)
    }

    private fun publishLegacy(temp: File, desiredName: String): PublishResult {
        @Suppress("DEPRECATION")
        val dir = File(Environment.getExternalStoragePublicDirectory(Environment.DIRECTORY_DOWNLOADS), "VapraLan")
        if (!dir.exists() && !dir.mkdirs()) throw PublishFailure("STORAGE_FAILED", "无法创建 Downloads/VapraLan")
        val existing = dir.listFiles()?.map { it.name }?.toHashSet() ?: throw PublishFailure("STORAGE_FAILED", "无法读取下载目录")
        val name = Pairing.uniqueName(desiredName, existing)
        val staging = File.createTempFile(".vapra-", ".part", dir)
        try {
            temp.inputStream().use { input -> staging.outputStream().use { out -> input.copyTo(out, 1 shl 20) } }
            val dest = File(dir, name)
            if (!staging.renameTo(dest)) throw IOException("rename to Downloads failed")
            MediaScannerConnection.scanFile(context, arrayOf(dest.absolutePath), arrayOf("application/octet-stream"), null)
            return PublishResult(name, dest.absolutePath, null)
        } catch (e: Exception) {
            staging.delete()
            if (e is PublishFailure) throw e
            throw PublishFailure("STORAGE_FAILED", "手机保存失败：" + (e.message ?: "存储错误"))
        }
    }
}
