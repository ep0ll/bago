package docker

# Example BuildKit evaluation policy for monorepo-matrix.
default allow := true

deny[msg] if {
	input.local.name == "netrc"
	not input.env["CI"]
	msg := "netrc secret requires CI environment variable"
}
