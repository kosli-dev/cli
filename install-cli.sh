#!/bin/sh
set -eu

# This script downloads the OS- and architecture-specific Kosli CLI binary,
# extracts it, and moves the executable to a directory in your PATH.

# --- Configuration ---
CLI_OS="unknown"
ARCH="unknown"
VERSION=""
FILE_NAME="kosli"
DEBUG=false
GITHUB_TOKEN=""
TARGET_INSTALL_DIR=""

# --- Debug function ---
debug_print() {
    if [ "$DEBUG" = true ]; then
        echo "DEBUG: $1" >&2
    fi
}

# --- Zip extraction (Windows) ---
# Git Bash does not always ship unzip. Windows 10 1803 and later ship tar.exe
# (bsdtar), which reads zip files; Git Bash's own tar does not.
extract_zip() {
    if command -v unzip >/dev/null 2>&1; then
        debug_print "Extracting $1 with unzip"
        unzip -o "$1"
        return
    fi
    if [ -n "${SYSTEMROOT:-}" ] && command -v cygpath >/dev/null 2>&1; then
        WINDOWS_TAR="$(cygpath -u "$SYSTEMROOT")/System32/tar.exe"
        if [ -x "$WINDOWS_TAR" ]; then
            debug_print "unzip not found, extracting $1 with $WINDOWS_TAR"
            "$WINDOWS_TAR" -xf "$1"
            return
        fi
    fi
    echo "Error: could not extract $1: unzip is not installed and Windows' tar.exe was not found."
    echo "Install unzip, or extract $1 by hand and move kosli.exe to a directory in your PATH."
    exit 1
}

# --- Parse arguments ---
while [ $# -gt 0 ]; do
    case $1 in
        --debug)
            DEBUG=true
            debug_print "Debug mode enabled"
            shift
            ;;
        --token)
            if [ -n "${2:-}" ]; then
                GITHUB_TOKEN="$2"
                debug_print "GitHub token provided"
                shift 2
            else
                echo "Error: --token requires a value"
                exit 1
            fi
            ;;
        *)
            VERSION=$1
            debug_print "Version specified: $VERSION"
            shift
            ;;
    esac
done

# --- Check existing installation ---
debug_print "Checking for existing Kosli installation"
if command -v kosli >/dev/null 2>&1; then
    if command -v brew >/dev/null 2>&1 && brew list kosli-cli >/dev/null 2>&1; then
        echo "Kosli was installed via Homebrew. Please use 'brew upgrade kosli-cli' instead."
        exit 1
    fi

    EXISTING_KOSLI_PATH=$(command -v kosli)
    debug_print "Existing Kosli found at: $EXISTING_KOSLI_PATH"
    EXISTING_KOSLI_DIR=$(dirname "$EXISTING_KOSLI_PATH")
    debug_print "Existing Kosli directory: $EXISTING_KOSLI_DIR"
    
    TARGET_INSTALL_DIR="$EXISTING_KOSLI_DIR"
fi

# --- Version Selection ---
if [ -n "$VERSION" ]; then
    echo "Downloading specified version $VERSION of Kosli CLI..."
    debug_print "Using specified version: $VERSION"
else
    echo "Detecting the latest version of Kosli CLI..."
    debug_print "Fetching latest version from GitHub API"
    
    # Retry mechanism for fetching the latest version
    RETRY_COUNT=0
    MAX_RETRIES=5
    while [ $RETRY_COUNT -lt $MAX_RETRIES ]; do
        if [ -n "$GITHUB_TOKEN" ]; then
            debug_print "Using GitHub token for API request"
            METADATA=$(curl -s -H "Authorization: token $GITHUB_TOKEN" "https://api.github.com/repos/kosli-dev/cli/releases/latest")
        else
            debug_print "Using unauthenticated API request"
            METADATA=$(curl -s "https://api.github.com/repos/kosli-dev/cli/releases/latest")
        fi
        debug_print "GitHub API response: $METADATA"
        
        # Check if the response contains the expected tag_name
        if echo "$METADATA" | grep -q '"tag_name":'; then
            TAG_NAME=$(echo "$METADATA" | grep '"tag_name":')
            debug_print "GitHub API response tag: $TAG_NAME"
            LATEST_TAG=$(echo "$TAG_NAME" | sed -E 's/.*"([^"]+)".*/\1/')
            debug_print "GitHub API response tag: $LATEST_TAG"
            if [ -z "$LATEST_TAG" ]; then
                echo "Error: Could not fetch the latest version tag from GitHub."
                exit 1
            fi
            VERSION=$LATEST_TAG
            echo "Latest version is $VERSION. Downloading..."
            debug_print "Set VERSION to: $VERSION"
            break
        else
            echo "Warning: GitHub API response did not contain a valid tag_name. Retrying in 5 seconds..."
            sleep 5
            RETRY_COUNT=$((RETRY_COUNT + 1))
            if [ $RETRY_COUNT -eq $MAX_RETRIES ]; then
                echo "Error: GitHub rate limit exceeded too many times."
                exit 1
            fi
        fi
    done
fi
echo ""

# Strip the 'v' prefix for use in the filename, e.g., v2.11.22 -> 2.11.22
VERSION_FILENAME=$(echo "$VERSION" | sed 's/^v//')
debug_print "VERSION_FILENAME after stripping 'v': $VERSION_FILENAME"

# --- OS and Architecture Detection ---
debug_print "Detecting OS and architecture"
debug_print "uname -s output: $(uname -s)"
debug_print "uname -m output: $(uname -m)"

UNAME_S=$(uname -s)
if echo "$UNAME_S" | grep -q -E -i "(cygwin|mingw|msys|windows)"; then
    CLI_OS="windows"
    ARCH="amd64"
    FILE_NAME="${FILE_NAME}.exe"
    debug_print "Detected Windows OS"
elif echo "$UNAME_S" | grep -q -i "darwin"; then
    CLI_OS="darwin"
    debug_print "Detected Darwin/macOS"
    UNAME_M=$(uname -m)
    if [ "$UNAME_M" = "arm64" ]; then
      ARCH="arm64"
      debug_print "Detected ARM64 architecture"
    else
      ARCH="amd64"
      debug_print "Detected AMD64 architecture"
    fi
else
    CLI_OS="linux"
    debug_print "Detected Linux OS"
    MACHINE_TYPE="$(uname -m)"
    debug_print "Machine type: $MACHINE_TYPE"
    case $MACHINE_TYPE in
        amd64 | x86_64 | x64)
            ARCH="amd64"
            debug_print "Mapped to AMD64 architecture"
            ;;
        aarch64 | arm64)
            ARCH="arm64"
            debug_print "Mapped to ARM64 architecture"
            ;;
        s390x)
            ARCH="s390x"
            debug_print "Mapped to s390x architecture"
            ;;
        *)
            echo "Error: Unsupported Linux architecture: $MACHINE_TYPE"
            echo "Kosli CLI is only available for amd64, arm64, and s390x on Linux."
            exit 1
            ;;
    esac
fi

debug_print "Final values - CLI_OS: $CLI_OS, ARCH: $ARCH, FILE_NAME: $FILE_NAME"

# --- Download and Extract ---
# The download is a .tar.gz or .zip file which needs to be extracted
if [ "$CLI_OS" = "windows" ]; then
    URL="https://github.com/kosli-dev/cli/releases/download/${VERSION}/kosli_${VERSION_FILENAME}_${CLI_OS}_${ARCH}.zip"
    debug_print "Windows URL constructed: $URL"
    echo "Downloading from: $URL"
    # Download and extract for Windows
    debug_print "Starting Windows download and extraction"
    if ! curl -L --fail "$URL" -o kosli.zip; then
        echo "Error: Download failed. Please check the URL and your network connection."
        exit 1
    fi
    debug_print "Download completed, extracting zip file"
    extract_zip kosli.zip
    debug_print "Extraction completed"
else
    URL="https://github.com/kosli-dev/cli/releases/download/${VERSION}/kosli_${VERSION_FILENAME}_${CLI_OS}_${ARCH}.tar.gz"
    debug_print "Unix URL constructed: $URL"
    echo "Downloading from: $URL"
    # Download and extract for Linux and Darwin
    debug_print "Starting Unix download and extraction"
    if ! curl -L --fail "$URL" | tar zx; then
        echo "Error: Download or extraction failed. Please check the URL and your network connection."
        exit 1
    fi
    debug_print "Download and extraction completed"
fi

# --- Installation ---
# Move the extracted binary to a directory in the user's PATH
echo "Installing Kosli CLI..."
debug_print "Starting installation process"
debug_print "Current PATH: $PATH"

if [ -n "$TARGET_INSTALL_DIR" ]; then
    INSTALL_DIRS="$TARGET_INSTALL_DIR"
else
    INSTALL_DIRS="/usr/local/bin /usr/bin /opt/bin"
fi

# Check directories one by one instead of using set --
for dir in $INSTALL_DIRS; do
    debug_print "Checking directory: $dir"
    # Check if destination directory exists and is in the PATH
    if [ -d "$dir" ] && echo "$PATH" | grep -q "$dir"; then
        debug_print "Directory $dir exists and is in PATH"
        debug_print "Attempting to move $FILE_NAME to $dir"
        if mv "$FILE_NAME" "$dir/"; then
            echo ""
            echo "✅ Kosli CLI was successfully installed in $dir"
            echo "Running 'kosli version' to verify:"
            debug_print "Installation successful, running version check"
            kosli version
            exit 0
        else
            echo ""
            echo "Attempting to install with sudo..."
            echo "We'd like to install the Kosli CLI executable in '$dir'. Please enter your password if prompted."
            debug_print "Regular move failed, trying with sudo"
            if sudo mv "$FILE_NAME" "$dir/"; then
                echo ""
                echo "✅ Kosli CLI was successfully installed in $dir"
                echo "Running 'kosli version' to verify:"
                debug_print "Sudo installation successful, running version check"
                kosli version
                exit 0
            fi
            debug_print "Sudo move also failed for $dir"
        fi
    else
        debug_print "Directory $dir either doesn't exist or is not in PATH"
    fi
done

debug_print "All installation attempts failed"
echo ""
echo "Error: Could not install Kosli CLI."
echo "Please move the '$FILE_NAME' executable manually to a directory in your \$PATH."
echo "For example, you can run: sudo mv \"$FILE_NAME\" /usr/local/bin/"
exit 1