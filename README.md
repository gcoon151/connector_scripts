# connector_scripts
These all assume you're following the docs: 
https://cloud.ibm.com/docs/satellite?topic=satellite-run-agent-locally

A few scripts I find handy to do some Satellite Connector things quickly. 
Note this is a work in progress.

---

## Directories & Examples

- [**`Operator/`**](Operator/README.md): **Satellite Connector Kubernetes / OpenShift Operator** with native OpenShift in-cluster build and deployment instructions and 4-domain visual status pipeline.
- [**`OpenShift_Example/`**](OpenShift_Example/): Manifests for deploying the connector agent on OpenShift.
- [**`Ansible_Example/`**](Ansible_Example/): Deploying connector agents via Podman and systemd with Ansible.
- [**`OnCloudEgress_Example/`**](OnCloudEgress_Example/): Cloud endpoint and local agent egress configuration.
- [**`vulnerabilities/`**](vulnerabilities/): Container vulnerability scanning helper scripts.
