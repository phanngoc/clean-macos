@echo off
rem Runs the .sh of the same name with Git Bash, from PowerShell or cmd. Plain "bash" there is WSL's bash.
setlocal
set "GITBASH=%ProgramFiles%\Git\bin\bash.exe"
if not exist "%GITBASH%" set "GITBASH=%LocalAppData%\Programs\Git\bin\bash.exe"
if not exist "%GITBASH%" for /f "delims=" %%G in ('where git 2^>nul') do if exist "%%~dpG..\bin\bash.exe" set "GITBASH=%%~dpG..\bin\bash.exe"
if not exist "%GITBASH%" (
  echo error: Git Bash not found 1>&2
  exit /b 1
)
"%GITBASH%" "%~dpn0.sh" %*
exit /b %ERRORLEVEL%
