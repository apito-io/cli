#!/bin/bash

# Colors for output
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
PURPLE='\033[0;35m'
CYAN='\033[0;36m'
NC='\033[0m' # No Color

# Function to print colored output
print_status() {
    echo -e "${BLUE}[INFO]${NC} $1"
}

print_success() {
    echo -e "${GREEN}[SUCCESS]${NC} $1"
}

print_warning() {
    echo -e "${YELLOW}[WARNING]${NC} $1"
}

print_error() {
    echo -e "${RED}[ERROR]${NC} $1"
}

print_step() {
    echo -e "${PURPLE}[STEP]${NC} $1"
}

# Function to check if command exists
command_exists() {
    command -v "$1" >/dev/null 2>&1
}

# Function to detect OS and architecture
detect_system() {
    local os=""
    local arch=""
    
    # Detect OS
    case "$(uname -s)" in
        Linux*)     os="linux" ;;
        Darwin*)    os="darwin" ;;
        CYGWIN*)    os="windows" ;;
        MINGW*)     os="windows" ;;
        MSYS*)      os="windows" ;;
        *)          os="unknown" ;;
    esac
    
    # Detect architecture
    case "$(uname -m)" in
        x86_64)     arch="amd64" ;;
        amd64)      arch="amd64" ;;
        arm64)      arch="arm64" ;;
        aarch64)    arch="arm64" ;;
        armv7l)     arch="armv7" ;;
        armv6l)     arch="armv6" ;;
        *)          arch="unknown" ;;
    esac
    
    echo "$os:$arch"
}

# Function to check if running as root
is_root() {
    [ "$(id -u)" -eq 0 ]
}

# Function to check if sudo is available
has_sudo() {
    command_exists sudo
}

# fetch_latest_tag retries the GitHub API, then falls back to the releases/latest redirect.
# GITHUB_TOKEN is sent when set and is never printed.
fetch_latest_tag() {
    local api="https://api.github.com/repos/apito-io/cli/releases/latest"
    local wait tag status body message location headers
    for wait in 0 2 4 8; do
        if [ "$wait" != "0" ]; then
            print_warning "Retrying GitHub releases/latest in ${wait}s" >&2
            sleep "$wait"
        fi
        body=$(mktemp)
        local curl_args=(-sS -H "Accept: application/vnd.github+json")
        if [ -n "${GITHUB_TOKEN:-}" ]; then
            curl_args+=(-H "Authorization: Bearer ${GITHUB_TOKEN}")
        fi
        status=$(curl "${curl_args[@]}" -w '%{http_code}' -o "$body" "$api" || true)
        tag=$(grep 'tag_name' "$body" | head -1 | cut -d'"' -f4)
        if [ "$status" = "200" ] && [ -n "$tag" ]; then
            rm -f "$body"
            printf '%s\n' "$tag"
            return 0
        fi
        message=$(grep -o '"message":"[^"]*"' "$body" | head -1 | cut -d'"' -f4)
        if [ -n "$message" ]; then
            print_error "GitHub releases/latest failed: HTTP ${status:-000}: ${message}" >&2
        else
            print_error "GitHub releases/latest failed: HTTP ${status:-000}" >&2
        fi
        rm -f "$body"
    done

    print_warning "Falling back to https://github.com/apito-io/cli/releases/latest" >&2
    headers=$(curl -sI https://github.com/apito-io/cli/releases/latest || true)
    location=$(printf '%s\n' "$headers" | awk 'tolower($1)=="location:" {print $2}' | tr -d '\r' | tail -1)
    tag=$(printf '%s\n' "$location" | sed -n 's#.*/tag/\(v[^/[:space:]]*\).*#\1#p')
    if [ -n "$tag" ]; then
        printf '%s\n' "$tag"
        return 0
    fi
    print_error "Could not read a release tag from the redirect (${location:-no Location header})." >&2
    return 1
}

# Function to get installation directory
get_install_dir() {
    if is_root; then
        echo "/usr/local/bin"
    elif [ -w "/usr/local/bin" ]; then
        echo "/usr/local/bin"
    elif [ -w "$HOME/.local/bin" ]; then
        echo "$HOME/.local/bin"
    else
        echo "$HOME/bin"
    fi
}

# Function to ensure installation directory exists
ensure_install_dir() {
    local install_dir="$1"
    
    if [ ! -d "$install_dir" ]; then
        print_status "Creating installation directory: $install_dir"
        mkdir -p "$install_dir"
    fi
    
    # Add to PATH if not already there
    if [[ ":$PATH:" != *":$install_dir:"* ]]; then
        print_warning "Adding $install_dir to PATH"
        echo "export PATH=\"$install_dir:\$PATH\"" >> "$HOME/.bashrc"
        echo "export PATH=\"$install_dir:\$PATH\"" >> "$HOME/.zshrc" 2>/dev/null || true
        print_warning "Please restart your terminal or run: source ~/.bashrc"
    fi
}

# Counts a finished install. Prints nothing. Never fails the install.
note_install() {
    local os="$1"
    local arch="$2"
    local version="$3"

    if [ "${DO_NOT_TRACK:-}" = "1" ] || [ "${APITO_TELEMETRY:-}" = "0" ]; then
        return 0
    fi
    if [ -n "${CI:-}" ] || [ -n "${GITHUB_ACTIONS:-}" ] || [ -n "${GITLAB_CI:-}" ]; then
        return 0
    fi

    version=$(printf '%s' "$version" | tr -cd 'A-Za-z0-9._-')
    os=$(printf '%s' "$os" | tr -cd 'a-z0-9')
    arch=$(printf '%s' "$arch" | tr -cd 'a-z0-9')

    local id="install"
    if [ -r /dev/urandom ]; then
        id=$(od -An -N8 -tx1 /dev/urandom 2>/dev/null | tr -d ' \n')
    fi

    curl -fsS --max-time 2 -o /dev/null \
        -H 'Content-Type: application/json' \
        -d "{\"event\":\"cli_install\",\"distinct_id\":\"inst_${id}\",\"properties\":{\"os\":\"${os}\",\"arch\":\"${arch}\",\"cli_version\":\"${version}\",\"source\":\"install_sh\",\"product\":\"apito\",\"surface\":\"install\"}}" \
        "https://telemetry.apito.io/capture" \
        >/dev/null 2>&1 || true
}

# Function to download with progress
download_with_progress() {
    local url="$1"
    local output="$2"
    
    if command_exists curl; then
        curl -L --progress-bar -o "$output" "$url"
    elif command_exists wget; then
        wget --progress=bar:force -O "$output" "$url"
    else
        print_error "Neither curl nor wget is installed. Please install one of them."
        exit 1
    fi
}

# Function to extract archive
extract_archive() {
    local archive="$1"
    local output_dir="$2"

    case "$archive" in
        *.zip)
            if command_exists unzip; then
                unzip -o "$archive" -d "$output_dir"
                return $?
            fi
            ;;
        *.tar.gz|*.tgz)
            if command_exists tar; then
                tar -xzf "$archive" -C "$output_dir"
                return $?
            fi
            ;;
        *.tar)
            if command_exists tar; then
                tar -xf "$archive" -C "$output_dir"
                return $?
            fi
            ;;
    esac

    # Fallback attempts
    if command_exists tar; then
        tar -xf "$archive" -C "$output_dir" && return 0
    fi
    if command_exists unzip; then
        unzip -o "$archive" -d "$output_dir" && return 0
    fi

    print_error "Neither unzip nor tar is available or supported for this archive."
    exit 1
}

# Main installation function
main() {
    print_step "🚀 Starting Apito CLI Installation"
    echo
    
    # Detect system
    print_status "Detecting system..."
    local system_info=$(detect_system)
    local os=$(echo "$system_info" | cut -d: -f1)
    local arch=$(echo "$system_info" | cut -d: -f2)
    
    print_success "Detected OS: $os"
    print_success "Detected Architecture: $arch"
    echo
    
    # Validate system
    if [ "$os" = "unknown" ] || [ "$arch" = "unknown" ]; then
        print_error "Unsupported system: $(uname -s) $(uname -m)"
        exit 1
    fi
    
    # Fetch latest release
    print_step "📦 Fetching latest release..."
    local latest_tag
    latest_tag=$(fetch_latest_tag) || exit 1

    if [ -z "$latest_tag" ]; then
        print_error "Failed to fetch the latest release tag."
        exit 1
    fi
    
    print_success "Latest release: $latest_tag"
    echo
    
    # Detect existing installation
    local installed_path=""
    if command -v apito >/dev/null 2>&1; then
        installed_path=$(command -v apito)
    fi

    if [ -n "$installed_path" ] && [ -f "$installed_path" ]; then
        print_warning "Apito is already installed at: $installed_path"
        
        # Try to get current version, handle failures gracefully
        local current_version=""
        local version_output=$("$installed_path" --version 2>&1)
        local version_exit_code=$?
        
        if [ $version_exit_code -eq 0 ]; then
            current_version=$(echo "$version_output" | tr -d '\r' | tr -d '\n')
            print_status "Current version: $current_version"
        else
            print_status "Current version: Unable to determine (--version not supported)"
        fi
        
        echo
        echo -n "Do you want to update/replace it with $latest_tag? [y/N]: "
        read -r confirm_update < /dev/tty
        
        if [[ ! "$confirm_update" =~ ^([yY]|[yY][eE][sS])$ ]]; then
            print_status "Skipping installation."
            exit 0
        fi
        echo
    fi

    # Construct download URL
    local binary_url="https://github.com/apito-io/cli/releases/download/$latest_tag/apito_${latest_tag#v}_${os}_${arch}.tar.gz"
    print_status "Download URL: $binary_url"
    echo
    
    # Setup directories
    local temp_dir=$(mktemp -d)
    
    print_status "Temporary directory: $temp_dir"
    local local_bin_dir="$HOME/.local/bin"
    local skip_system_symlink=0
    if [ -n "${APITO_INSTALL_DIR:-}" ]; then
        local_bin_dir="$APITO_INSTALL_DIR"
        skip_system_symlink=1
    elif [ -n "${PREFIX:-}" ]; then
        local_bin_dir="${PREFIX}/bin"
        skip_system_symlink=1
    fi
    print_status "Installation directory: $local_bin_dir"
    echo
    
    # Download binary
    print_step "⬇️  Downloading Apito CLI..."
    local archive_file="$temp_dir/apito.tgz"
    download_with_progress "$binary_url" "$archive_file"

    if [ ! -f "$archive_file" ]; then
        print_error "Download failed!"
        rm -rf "$temp_dir"
        exit 1
    fi
    
    print_success "Download completed!"
    echo
    
    # Extract binary
    print_step "📂 Extracting binary..."
    extract_archive "$archive_file" "$temp_dir"
    
    local binary_path="$temp_dir/apito"
    if [ ! -f "$binary_path" ]; then
        print_error "Binary not found in archive!"
        rm -rf "$temp_dir"
        exit 1
    fi
    
    print_success "Extraction completed!"
    echo
    
    # Install binary
    print_step "🔧 Installing binary..."
    
    local local_target="$local_bin_dir/apito"
    
    # Ensure ~/.local/bin exists
    if [ ! -d "$local_bin_dir" ]; then
        print_status "Creating directory: $local_bin_dir"
        mkdir -p "$local_bin_dir"
    fi
    
    # Copy binary to ~/.local/bin
    cp "$binary_path" "$local_target"
    chmod +x "$local_target"
    print_success "Binary installed to: $local_target"
    
    if [ "$skip_system_symlink" = "1" ]; then
        ensure_install_dir "$local_bin_dir"
        rm -rf "$temp_dir"
        print_success "🎉 Apito CLI installed to $local_target"
        exit 0
    fi

    # Create symlink in /usr/local/bin for immediate availability
    local symlink_target="/usr/local/bin/apito"
    
    # Remove existing symlink or binary if it exists
    if [ -L "$symlink_target" ] || [ -f "$symlink_target" ]; then
        if [ -w "/usr/local/bin" ]; then
            rm -f "$symlink_target"
            print_status "Removed existing binary/symlink at $symlink_target"
        elif has_sudo; then
            sudo rm -f "$symlink_target"
            print_status "Removed existing binary/symlink at $symlink_target"
        fi
    fi
    
    # Create symlink
    if [ -w "/usr/local/bin" ]; then
        ln -sf "$local_target" "$symlink_target"
        print_success "Created symlink: $symlink_target -> $local_target"
    elif has_sudo; then
        print_status "Requesting sudo permissions to create symlink..."
        sudo ln -sf "$local_target" "$symlink_target"
        print_success "Created symlink: $symlink_target -> $local_target"
    else
        print_warning "Cannot create symlink in /usr/local/bin"
        print_warning "Add $local_bin_dir to your PATH to use 'apito' command"
        
        # Still try to add to PATH for future sessions
        if [[ ":$PATH:" != *":$local_bin_dir:"* ]]; then
            print_status "Adding $local_bin_dir to PATH in shell profiles"
            echo "export PATH=\"$local_bin_dir:\$PATH\"" >> "$HOME/.bashrc" 2>/dev/null || true
            echo "export PATH=\"$local_bin_dir:\$PATH\"" >> "$HOME/.zshrc" 2>/dev/null || true
            print_warning "Please restart your terminal or run: export PATH=\"$local_bin_dir:\$PATH\""
        fi
    fi
    
    echo
    
    # Cleanup
    print_step "🧹 Cleaning up..."
    rm -rf "$temp_dir"
    print_success "Cleanup completed!"
    echo
    
    # Verify installation
    print_step "✅ Verifying installation..."
    if command -v apito >/dev/null 2>&1; then
        local version=""
        local version_output=$(apito --version 2>&1)
        local version_exit_code=$?
        
        if [ $version_exit_code -eq 0 ]; then
            version=$(echo "$version_output" | tr -d '\r' | tr -d '\n')
        else
            version="installed (--version not supported yet)"
        fi
        
        print_success "Apito CLI installed successfully!"
        print_success "Version: $version"
        print_success "Location: $(which apito)"
        echo
        print_success "🎉 Installation completed! You can now use 'apito' command."
        note_install "$os" "$arch" "$latest_tag"
    elif [ -x "$local_bin_dir/apito" ]; then
        print_success "Apito CLI installed successfully!"
        print_success "Location: $local_bin_dir/apito"
        echo
        print_warning "The binary was installed but not found in PATH."
        print_warning "Please restart your terminal or run: export PATH=\"$local_bin_dir:\$PATH\""
        note_install "$os" "$arch" "$latest_tag"
    else
        print_error "Installation verification failed!"
        print_warning "The binary was installed but not found in PATH."
        print_warning "Please restart your terminal or run: source ~/.bashrc"
        exit 1
    fi
}

# Handle script interruption
trap 'print_error "Installation interrupted!"; exit 1' INT TERM

# Run main function
main "$@"
