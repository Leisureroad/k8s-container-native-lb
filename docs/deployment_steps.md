# 1. Set all environment variables.

Change .env.example 's variable.
Execute .env.example:
sh .env.example
 
# 2. Build image （Use Cloud Build）
  On operation host (doesn't needs to be k8s master node)
# install go
# install kubectl

  Change cloudbuild.yaml's repo name.
  gcloud builds submit --config=cloudbuild.yaml --project=round-catfish-451605-c4
  
  Copy image onto master node
  gcloud compute scp --recurse 20251010proj41cilium/k8s-container-native-lb-unified-operator kub-m:~/ --zone=asia-southeast1-a

# 3. Install CRDs
  make install

# 4. Deploy image 

  make deploy IMG=asia-southeast1-docker.pkg.dev/round-catfish-451605-c4/k8s-operator-repo/k8s-lb-operator:v0.4.11