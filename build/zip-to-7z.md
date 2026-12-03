# 可选的 Windows 7z 下载包

在 Windows 构建或发版机器上，用带 7zip/LZMA2 支持的系统 `tar.exe`，对已生成并检查过的 ZIP 分别执行：

```powershell
./build/zip-to-7z.ps1 -ZipPath ./dist/v2.3.3/ModbusAIStudio-2.3.3-Windows-x64.zip
./build/zip-to-7z.ps1 -ZipPath ./dist/v2.3.3/ModbusAIStudio-2.3.3-Windows-x64-Compat.zip
```

默认在 ZIP 旁创建同名 `.7z`，也可用 `-OutputPath` 指定新文件。脚本不覆盖已有文件；它解压输入、压缩、重新解压，并逐文件比较 SHA-256 和文件总数，成功后才生成目标文件并输出体积和校验值。应仅处理可信的发版 ZIP。压缩包包含 ZIP 中的全部文件，包括兼容版 DLL；不会压缩可执行文件本身或添加运行时依赖。

ZIP 仍是自动更新使用的发布资产；7z 仅作为可选的手动下载包，使用前需自行在发布流程中决定是否附加。提取 7z 需要支持该格式的解压程序。7z 是压缩格式，与用户的操作系统兼容性无关；兼容版程序仍依赖原有 Win7 工具链和 Mesa DLL。
