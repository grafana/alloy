# Integration tests

> **Note:** Only add tests here for behaviour specific to Docker or to other non-Kubernetes environments, such as bare metal. Otherwise, write a pipeline test or a `k8s` test. Refer to [Writing tests](../../docs/developer/writing-tests.md#consider-integration-tests).

This document provides an outline of how to run and add new integration tests to the project.

The purpose of these tests is to verify pipelines in different scenarios to catch issues between Alloy and external dependencies or other end-to-end workflows.

The tests are using a mix of  [testcontainers-go][] and [docker compose][].

There are two main paradigms for this:
- Use a base [docker compose][] to define the external dependencies, while [testcontainers-go][] is used to run Alloy as a container in the docker compose network. This allows for alloy to run in a privileged mode, and for clean setup/teardown of alloy.
- Use the same base [docker compose][] to define the external dependencies, and define a test-specific compose file with one-shot services that get started, used, and cleaned up when the integration test runs.

## Running tests

Execute the integration tests using the following command:

`go run .`

### Flags

* `--skip-build`: Run the integration tests without building Alloy (default: `false`)
* `--test`: Specifies a particular directory within the tests directory to run (default: runs all tests)
* `--stateful`: Run the tests in stateful mode (default: `false`).
This means that the data is not cleared between runs, and all queries use timestamps to differentiate data from different runs.
It's useful for a quick local feedback loop but not intended for CI. This flag is not supported for integration tests which define their own compose files.

## Adding new tests

Follow these steps to add a new integration test to the project:

1. If the test requires external resources, define them as Docker images within the `docker-compose.yaml` file.
2. Create a new directory under the tests directory to house the files for the new test.
3. Within the new test directory, create a file named `config.alloy` to hold the pipeline configuration you want to test.
4. Create a `_test.go` file within the new test directory. This file should contain the Go code necessary to run the test and verify the data processing through the pipeline. All test file should have `alloyintegrationtests` as a build tag.
5. If a test folder contains `test.yaml` this file will be read and parsed. This file can specify different setup requirements that the test have like mount or port mapping, and can also start additional containers before Alloy is started. Set `alloy_container.dockerfile` to a Dockerfile that layers on the integration image (build context is the repository root; the path is relative to the test directory unless absolute). The image tag is always `alloy-integration-tests-<dir>:latest`. Integration-test image builds and containers use `linux/amd64`. See [config.go](./config.go).
6. If a test folder contains `docker-compose.yaml` this file will be used instead of testcontainers to spin up services for the test.
6. Ensure any data is written with a unique `test_name` label that matches your assertions.
   * Since the tests are run concurrently, each Alloy instance used for a test queries for data that will match the `test_name`.
   * This ensures the correct data verification during the Go testing process.


[testcontainers-go]: https://github.com/testcontainers/testcontainers-go
[docker compose]: https://docs.docker.com/compose/
