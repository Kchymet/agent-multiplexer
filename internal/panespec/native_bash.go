package panespec

// Interactive Bash ignores BASH_ENV, and login Bash ignores --rcfile.
// For interactive logins replay the normal profiles in a controlled rc
// file. Bash's login_shell flag is then off, but HOME, the command, $0
// and positional parameters are untouched. Noninteractive logins still
// use Bash's own profile processing followed by BASH_ENV.
//
// Run this launcher with bash -p so it doesn't itself source BASH_ENV.
// Strip login switches only from options, never from the command or script.
const bashLauncher = `original=("$@")
login=no interactive=no
args=()
while (( $# )); do
    case $1 in
        --) break ;;
        --login) login=yes ;;
        --norc|--noprofile|--rcfile|--init-file|--posix) exec "$bash" "${original[@]}" ;;
        --*) args+=("$1") ;;
        -[!-]*)
            [[ $1 == *i* ]] && interactive=yes
            [[ $1 == *l* ]] && login=yes
            opt=${1//l/}
            [[ $opt == - ]] || args+=("$opt")
            if [[ $opt == *c* ]]; then shift; break; fi ;;
        *) break ;;
    esac
    shift
done
if [[ $login == yes ]]; then
    if [[ $interactive == yes || ( $# == 0 && -t 0 && -t 2 ) ]]; then
        exec "$bash" --rcfile "$tools/bash_login" "${args[@]}" "$@"
    fi
    exec "$bash" "${original[@]}"
fi
exec "$bash" --rcfile "$tools/bash_rc" "${original[@]}"
`

const bashLogin = `if [[ -r /etc/profile ]]; then source /etc/profile; fi
if [[ -r "$HOME/.bash_profile" ]]; then
    source "$HOME/.bash_profile"
elif [[ -r "$HOME/.bash_login" ]]; then
    source "$HOME/.bash_login"
elif [[ -r "$HOME/.profile" ]]; then
    source "$HOME/.profile"
fi
`
