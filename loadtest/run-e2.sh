#!/usr/bin/env bash
# Roda a matriz do experimento E2 (atualização de progresso).
# Uso: ./run-e2.sh <cliente> <binário do loadtest> <url do gateway> >> e2-raw.txt
#   ex.: ./run-e2.sh mac "go run ./loadtest" http://20.127.31.213
#        ./run-e2.sh azure ~/loadtest/loadtest http://localhost
# Para cada quantidade de livros (20 = pouca disputa, 1 = todos na mesma linha),
# cada quantidade de VUs e cada repetição, roda 30 s de carga.
set -u
client=$1
bin=$2
base=$3

for books in 20 1; do
  for vus in 1 10 50 100 200; do
    for rep in 1 2 3; do
      echo "### client=$client books=$books vus=$vus rep=$rep start=$(date +%H:%M:%S)"
      $bin -base "$base" -scenario progress -books "$books" -vus "$vus" -duration 30s 2>&1
      sleep 5 # pausa para o banco e o NATS esvaziarem antes da próxima
    done
  done
done
echo "### fim $(date +%H:%M:%S)"
