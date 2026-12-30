# Changelog

User-visible changes of `starshift`, newest first. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/). Versions follow [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## Unreleased

### Added

- The `version` command, with `--short` and `--output json`.
- The command overview with `starshift --help`, and the help of a command with `--help` after it.
- The list of error codes, each with its exit class, its meaning and its typical next action, in [docs/reference/error-codes.md](docs/reference/error-codes.md).
- The recognised environment variables are checked when a command starts: an invalid value is a usage error with the code `usage.invalid_environment_variable`, and every invalid variable is reported. With `--verbose`, a setting that an environment variable supplied is stated with the name of the variable.
- A JSON Schema file for each kind and major version of the JSON documents, `error/v1` and `version/v1`, in [docs/reference/schemas/](docs/reference/schemas/).
- Colour on a terminal: the word `Error` that starts an error is shown in colour when standard error is a terminal. `--no-color`, a value of `NO_COLOR` that is not empty and `TERM=dumb` turn colour off.
