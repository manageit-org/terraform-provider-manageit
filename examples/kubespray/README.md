# Kubernetes with Kubespray

Terraform creates the machines, the network and the load balancer and writes a
Kubespray inventory; [Kubespray](https://github.com/kubernetes-sigs/kubespray)
installs Kubernetes on them. Written for Kubespray v2.32.

## What is created

- A private network and subnet, on a router with an external gateway.
- A bastion with a reserved public IPv4 address. SSH is open to `admin_cidr` only.
- `control_plane_count` control-plane nodes (also etcd) in a placement group,
  and `worker_count` workers, none with a public address.
- With more than one control-plane node, a TCP load balancer on port 6443.

## How the nodes are reached

- **Out to the internet:** through the router, which translates their private
  addresses to its own. They need this to download packages and images.
- **SSH:** only through the bastion. Kubespray builds the jump from the
  `[bastion]` group; by hand, use `ssh -J root@BASTION root@NODE`.
- **The API server:** on its private address. From your computer, tunnel
  through the bastion (`ssh -L 6443:API_ADDRESS:6443 root@BASTION`) and set the
  `server` in your kubeconfig to `https://127.0.0.1:6443`.
- `public_api = true` puts a public address on the load balancer instead.
  Firewalls do not restrict who reaches a load balancer, so the API server is
  then open to the internet.

Servers trust the SSH key for `root`.

## Install

    export MANAGEIT_TOKEN=...
    terraform init
    terraform apply -var project=PROJECT_ID -var region=REGION_NAME -var admin_cidr=YOUR_ADDRESS/32

    git clone --branch v2.32.0 https://github.com/kubernetes-sigs/kubespray
    cd kubespray
    python3 -m venv venv && . venv/bin/activate
    pip install -r requirements.txt
    cp -r inventory/sample/group_vars ../inventory/k8s/   # keeps the files Terraform wrote
    ansible-playbook -i ../inventory/k8s/inventory.ini --become cluster.yml

The `zz-manageit.yml` files sort after the sample's, so their settings win.
Copying the sample `group_vars` adds files beside them and overwrites none.

## Notes

- A load balancer, a router gateway and public addresses are billed.
- A project has a limited number of public addresses; only the bastion (and the
  load balancer with `public_api`) use one here.
- Placement groups must be available on your account; if creating one fails as
  unknown, set `control_plane_policy = "none"`.
- `strict_spread` fails to create a node when no other physical host is free.
- Adding workers: raise `worker_count`, apply, then run Kubespray's `scale.yml`.
  Before lowering it, run `remove-node.yml` for the nodes that will go.
- This example creates no cloud controller or storage driver, so Kubernetes
  services of type `LoadBalancer` and dynamic volumes are not available.
