@echo off
rem 按本机安装路径修改后放入用户 Startup 目录。
start "dist-agent" "%USERPROFILE%\.local\bin\dist-agent.exe" worker --tray
